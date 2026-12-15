//
// s3sync-service - Realtime S3 synchronisation tool
// Copyright (c) 2020  Yevgeniy Valeyev
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program.  If not, see <http://www.gnu.org/licenses/>.
//

package service

import (
	"context"
	"fmt"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newBackupTestSite 构造最小备份测试站点（不经 setDefaults，字段直填）
func newBackupTestSite(resticPath string) *Site {
	return &Site{
		Name:            "backup-site",
		LocalPath:       "/data/backup-site",
		AccessKey:       "AKTESTNOTASECRET",
		SecretAccessKey: "SKTESTNOTASECRET",
		Exclusions:      []string{".[Dd][Ss]_[Ss]tore"},
		Backup: BackupConfig{
			Enabled:      true,
			RepoBucket:   "restic-bucket",
			RepoEndpoint: "oss-cn-test.aliyuncs.com",
			RepoPrefix:   "repos/site",
			Password:     "test-repo-password",
			ResticPath:   resticPath,
			Retention:    RetentionConfig{KeepDaily: 7, KeepWeekly: 4},
		},
	}
}

// writeFakeRestic 生成 fake restic 可执行 stub：argv+env 落盘记录、
// snapshots 可注入退出码（默认 1 = 仓库不存在）、backup 输出 summary JSONL。
func writeFakeRestic(t *testing.T, recordPath string) string {
	t.Helper()
	stubPath := filepath.Join(t.TempDir(), "fake-restic")
	script := `#!/bin/sh
printf 'ARGV:%s\n' "$*" >> "$STUB_RECORD"
env | grep -E '^(RESTIC_REPOSITORY|RESTIC_PASSWORD|AWS_ACCESS_KEY_ID|AWS_SECRET_ACCESS_KEY)=' >> "$STUB_RECORD"
case "$1" in
  snapshots) exit "${SNAPSHOTS_EXIT:-1}" ;;
  backup) printf '{"message_type":"status","percent_done":0.5}\n{"message_type":"summary","snapshot_id":"deadbeef1234","total_files_processed":3}\n' ;;
esac
exit 0
`
	if err := os.WriteFile(stubPath, []byte(script), 0o755); err != nil {
		t.Fatalf("写 fake restic stub 失败: %v", err)
	}
	t.Setenv("STUB_RECORD", recordPath)
	return stubPath
}

func readRecord(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 stub 记录失败: %v", err)
	}
	return string(b)
}

func TestResticRepository(t *testing.T) {
	tests := []struct {
		name             string
		endpoint, prefix string
		want             string
	}{
		{"无scheme补https", "oss-cn-test.aliyuncs.com", "repos/site", "s3:https://oss-cn-test.aliyuncs.com/restic-bucket/repos/site"},
		{"保留https", "https://oss-cn-test.aliyuncs.com", "repos/site", "s3:https://oss-cn-test.aliyuncs.com/restic-bucket/repos/site"},
		{"保留http内网", "http://minio:9000", "", "s3:http://minio:9000/restic-bucket"},
		{"尾斜杠容忍", "https://oss-cn-test.aliyuncs.com/", "/deep/path/", "s3:https://oss-cn-test.aliyuncs.com/restic-bucket/deep/path"},
	}
	for _, tt := range tests {
		site := newBackupTestSite("restic")
		site.Backup.RepoEndpoint = tt.endpoint
		site.Backup.RepoPrefix = tt.prefix
		if got := site.resticRepository(); got != tt.want {
			t.Errorf("%s: resticRepository() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestBackupEnv(t *testing.T) {
	site := newBackupTestSite("restic")
	env := site.backupEnv()
	want := []string{
		"RESTIC_REPOSITORY=s3:https://oss-cn-test.aliyuncs.com/restic-bucket/repos/site",
		"RESTIC_PASSWORD=test-repo-password",
		"AWS_ACCESS_KEY_ID=AKTESTNOTASECRET",
		"AWS_SECRET_ACCESS_KEY=SKTESTNOTASECRET",
	}
	if len(env) != len(want) {
		t.Fatalf("backupEnv() 长度 = %d, want %d: %v", len(env), len(want), env)
	}
	for i := range want {
		if env[i] != want[i] {
			t.Errorf("backupEnv()[%d] = %q, want %q", i, env[i], want[i])
		}
	}
}

// argv 零密钥：密码/AK/SK 只出现在 env，任何操作 argv 不得包含
func TestBackupArgsZeroSecretsInArgv(t *testing.T) {
	site := newBackupTestSite("restic")
	secrets := []string{"test-repo-password", "AKTESTNOTASECRET", "SKTESTNOTASECRET"}
	for _, op := range []string{"init", "snapshots", "backup", "forget", "prune", "check"} {
		for _, tok := range site.backupArgs(op) {
			for _, s := range secrets {
				if tok == s || strings.Contains(tok, s) {
					t.Errorf("%s argv 泄漏密钥: %q", op, tok)
				}
			}
		}
	}
}

func TestBackupArgs(t *testing.T) {
	site := newBackupTestSite("restic")
	tests := []struct {
		name string
		op   string
		want []string
	}{
		{"init", "init", []string{"init"}},
		{"snapshots探测", "snapshots", []string{"snapshots", "--json", "--tag", "backup-site"}},
		{"backup带tag与exclude", "backup", []string{"backup", "--json", "--tag", "backup-site", "/data/backup-site", "--exclude", "*?[Dd][Ss]_[Ss]tore"}},
		{"forget按保留", "forget", []string{"forget", "--tag", "backup-site", "--keep-daily", "7", "--keep-weekly", "4"}},
		{"prune", "prune", []string{"prune"}},
		{"check", "check", []string{"check"}},
	}
	for _, tt := range tests {
		got := site.backupArgs(tt.op)
		if fmt.Sprint(got) != fmt.Sprint(tt.want) {
			t.Errorf("%s: backupArgs(%q) = %v, want %v", tt.name, tt.op, got, tt.want)
		}
	}

	// retention 全零：forget 返回 nil 表示跳过
	site.Backup.Retention = RetentionConfig{}
	if got := site.backupArgs("forget"); got != nil {
		t.Errorf("retention 全零时 backupArgs(forget) = %v, want nil", got)
	}
}

func TestBackupExcludes(t *testing.T) {
	site := newBackupTestSite("restic")
	site.Exclusions = []string{
		".[Dd][Ss]_[Ss]tore", // 译得动
		"foo(bar|baz)",       // 译不动：warning 并跳过（宁多勿漏）
	}
	got := site.backupExcludes()
	want := []string{"*?[Dd][Ss]_[Ss]tore"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("backupExcludes() = %v, want %v（译不动的规则必须跳过而非中断）", got, want)
	}
}

func TestParseSnapshotID(t *testing.T) {
	out := `{"message_type":"status","percent_done":0.5}
{"message_type":"status","percent_done":1}
{"message_type":"summary","snapshot_id":"deadbeef1234","total_files_processed":3}
`
	if got := parseSnapshotID(out); got != "deadbeef1234" {
		t.Errorf("parseSnapshotID() = %q, want deadbeef1234", got)
	}
	if got := parseSnapshotID("not json at all"); got != "" {
		t.Errorf("非 JSON 输出应返回空串, got %q", got)
	}
	if got := parseSnapshotID(`{"message_type":"status","percent_done":1}`); got != "" {
		t.Errorf("无 summary 行应返回空串, got %q", got)
	}
}

// 契约：子进程收到完整 env（仓库/密码/AK/SK），argv 零密钥
func TestRunResticEnvContract(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "record.log")
	stubPath := writeFakeRestic(t, recordPath)
	site := newBackupTestSite(stubPath)

	if _, err := site.runRestic(context.Background(), site.backupArgs("snapshots")); err == nil {
		t.Fatalf("snapshots 默认退出码 1，应返回错误")
	}
	rec := readRecord(t, recordPath)
	for _, want := range []string{
		"RESTIC_REPOSITORY=s3:https://oss-cn-test.aliyuncs.com/restic-bucket/repos/site",
		"RESTIC_PASSWORD=test-repo-password",
		"AWS_ACCESS_KEY_ID=AKTESTNOTASECRET",
		"AWS_SECRET_ACCESS_KEY=SKTESTNOTASECRET",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("子进程环境缺少 %s", want)
		}
	}
	if strings.Contains(rec, "ARGV:snapshots --json --tag backup-site test-repo-password") {
		t.Errorf("argv 出现密码")
	}
	if strings.Count(rec, "ARGV:") != 1 {
		t.Errorf("stub 应只执行 1 次, 记录:\n%s", rec)
	}
}

// ctx 取消后 runRestic 不挂死（启动前取消 → 立即返回错误）
func TestRunResticCancelNoHang(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "record.log")
	stubPath := writeFakeRestic(t, recordPath)
	site := newBackupTestSite(stubPath)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	var err error
	go func() {
		_, err = site.runRestic(ctx, site.backupArgs("backup"))
		close(done)
	}()
	select {
	case <-done:
		if err == nil {
			t.Errorf("已取消的 ctx 应返回错误")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("runRestic 在 ctx 取消后 5s 未返回（挂死）")
	}
}

// 备份轮：仓库不存在 → 自动 init；快照 ID 解析；写恢复映射资料；forget 按保留策略执行
func TestRunBackupCycle(t *testing.T) {
	origPut := putBackupMetadata
	t.Cleanup(func() { putBackupMetadata = origPut })
	var metaKeys []string
	var metaBody []byte
	putBackupMetadata = func(ctx context.Context, s *Site, body []byte) error {
		metaKeys = append(metaKeys, backupMetaKey(s.Name))
		metaBody = body
		return nil
	}

	recordPath := filepath.Join(t.TempDir(), "record.log")
	stubPath := writeFakeRestic(t, recordPath)
	site := newBackupTestSite(stubPath)

	sid, err := site.runBackupCycle(context.Background())
	if err != nil {
		t.Fatalf("runBackupCycle 失败: %v", err)
	}
	if sid != "deadbeef1234" {
		t.Errorf("快照 ID = %q, want deadbeef1234", sid)
	}
	rec := readRecord(t, recordPath)
	for _, want := range []string{"ARGV:snapshots", "ARGV:init", "ARGV:backup", "ARGV:forget"} {
		if !strings.Contains(rec, want) {
			t.Errorf("备份轮记录缺少 %s\n%s", want, rec)
		}
	}
	if len(metaKeys) != 1 || metaKeys[0] != "s3sync-backup-meta/backup-site.json" {
		t.Errorf("映射资料 key = %v, want [s3sync-backup-meta/backup-site.json]", metaKeys)
	}
	for _, want := range []string{`"site_name": "backup-site"`, `"local_path": "/data/backup-site"`, `"restic_repository": "s3:https://oss-cn-test.aliyuncs.com/restic-bucket/repos/site"`} {
		if !strings.Contains(string(metaBody), want) {
			t.Errorf("映射资料缺少 %s:\n%s", want, metaBody)
		}
	}
	for _, secret := range []string{"test-repo-password", "AKTESTNOTASECRET", "SKTESTNOTASECRET"} {
		if strings.Contains(string(metaBody), secret) {
			t.Errorf("映射资料不得包含密钥 %q:\n%s", secret, metaBody)
		}
	}

	// 仓库已存在（snapshots 退出 0）→ 不再 init
	recordPath2 := filepath.Join(t.TempDir(), "record2.log")
	stubPath2 := writeFakeRestic(t, recordPath2)
	t.Setenv("SNAPSHOTS_EXIT", "0")
	site2 := newBackupTestSite(stubPath2)
	if _, err := site2.runBackupCycle(context.Background()); err != nil {
		t.Fatalf("runBackupCycle(仓库已存在) 失败: %v", err)
	}
	rec2 := readRecord(t, recordPath2)
	if strings.Contains(rec2, "ARGV:init") {
		t.Errorf("仓库已存在时不应 init:\n%s", rec2)
	}

	// retention 全零 → 无 forget
	recordPath3 := filepath.Join(t.TempDir(), "record3.log")
	stubPath3 := writeFakeRestic(t, recordPath3)
	site3 := newBackupTestSite(stubPath3)
	site3.Backup.Retention = RetentionConfig{}
	if _, err := site3.runBackupCycle(context.Background()); err != nil {
		t.Fatalf("runBackupCycle(零保留) 失败: %v", err)
	}
	if rec3 := readRecord(t, recordPath3); strings.Contains(rec3, "ARGV:forget") {
		t.Errorf("retention 全零时不应 forget:\n%s", rec3)
	}
}

func TestBackupMetaKey(t *testing.T) {
	tests := []struct{ siteName, want string }{
		{"vault", "s3sync-backup-meta/vault.json"},
		{"bucket/path", "s3sync-backup-meta/bucket_path.json"},
		{"a:b", "s3sync-backup-meta/a_b.json"},
	}
	for _, tt := range tests {
		if got := backupMetaKey(tt.siteName); got != tt.want {
			t.Errorf("backupMetaKey(%q) = %q, want %q", tt.siteName, got, tt.want)
		}
	}
}

// restic 不可用：报错进 LastError、不启动调度、可重复调用（修配置重启可重试）
func TestStartBackupSchedulerResticMissing(t *testing.T) {
	site := newBackupTestSite("/nonexistent/restic-path")
	backupStatuses.Delete(site.Name)
	backupSchedulers.Delete(site.Name)
	t.Cleanup(func() {
		backupStatuses.Delete(site.Name)
		backupSchedulers.Delete(site.Name)
	})

	site.startBackupScheduler(context.Background())
	status := GetBackupStatus(site.Name)
	snapshot := status.snapshot()
	if snapshot.LastError == "" {
		t.Errorf("restic 不可用时 LastError 应非空")
	}
	if !strings.Contains(snapshot.LastError, "restic") {
		t.Errorf("LastError 应指明 restic 不可用: %q", snapshot.LastError)
	}
	if _, running := backupSchedulers.Load(site.Name); running {
		t.Errorf("restic 不可用时不应注册调度器标记（允许重试）")
	}
	// 可重复调用不 panic
	site.startBackupScheduler(context.Background())
}

// 备份通路 metrics：成功打 last_success_timestamp gauge，失败计 errorsMetric backup scope
func TestBackupMetrics(t *testing.T) {
	site := newBackupTestSite("restic")

	// 成功时间戳 gauge
	site.markBackupSuccess()
	if v := testutil.ToFloat64(lastBackupSuccessMetric.WithLabelValues(site.LocalPath, site.Name)); v <= 0 {
		t.Errorf("markBackupSuccess 后 gauge 应 > 0, got %v", v)
	}

	// 失败计数：init 永远失败的 stub（snapshots 与 init 都非 0 退出）
	recordPath := filepath.Join(t.TempDir(), "record.log")
	t.Setenv("STUB_RECORD", recordPath)
	failStub := filepath.Join(t.TempDir(), "restic-fail")
	script := `#!/bin/sh
printf 'ARGV:%s\n' "$*" >> "$STUB_RECORD"
exit 3
`
	if err := os.WriteFile(failStub, []byte(script), 0o755); err != nil {
		t.Fatalf("写 fail stub 失败: %v", err)
	}
	site2 := newBackupTestSite(failStub)
	errScope := testutil.ToFloat64(errorsMetric.WithLabelValues(site2.LocalPath, site2.Backup.RepoBucket, site2.Backup.RepoPrefix, site2.Name, "backup"))
	if _, err := site2.runBackupCycle(context.Background()); err == nil {
		t.Fatalf("init 失败的 stub 应让 runBackupCycle 报错")
	}
	got := testutil.ToFloat64(errorsMetric.WithLabelValues(site2.LocalPath, site2.Backup.RepoBucket, site2.Backup.RepoPrefix, site2.Name, "backup"))
	if got != errScope+1 {
		t.Errorf("备份失败应使 errorsMetric(backup) +1: before=%v after=%v", errScope, got)
	}
}
