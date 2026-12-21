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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withTestConfig 临时替换包级 config，测试结束还原
func withTestConfig(t *testing.T, cfg *Config) {
	t.Helper()
	orig := config
	config = cfg
	t.Cleanup(func() { config = orig })
}

// waitForCondition 轮询等待条件成立，超时即失败
func waitForCondition(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("条件未在超时内成立: %s", desc)
}

// triggerPost 按路径发手动触发请求，返回 recorder
func triggerPost(t *testing.T, path, name string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := http.NewRequest("POST", path, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 触发端点要求 X-Requested-With（CSRF 防护），与控制台页面 fetch 一致
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.SetPathValue("name", name)
	rr := httptest.NewRecorder()
	handlerMap := map[string]http.HandlerFunc{
		"/api/sites/x/push":   manualPushHandler,
		"/api/sites/x/pull":   manualPullHandler,
		"/api/sites/x/backup": manualBackupHandler,
	}
	handlerMap[path].ServeHTTP(rr, req)
	return rr
}

func TestRunGuardConcurrency(t *testing.T) {
	var g runGuard
	acquired := 0
	done := make(chan struct{})
	for i := 0; i < 16; i++ {
		go func() {
			if g.tryAcquire() {
				acquired++
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 16; i++ {
		<-done
	}
	if acquired != 1 {
		t.Fatalf("CAS 互斥失效: %d 个 goroutine 同时拿到 guard", acquired)
	}
	g.release()
	if !g.tryAcquire() {
		t.Fatal("release 后应可再次获取")
	}
}

func TestTriggerTimeout(t *testing.T) {
	cases := map[time.Duration]time.Duration{
		30 * time.Minute: 29 * time.Minute,
		2 * time.Minute:  5 * time.Minute,
		5 * time.Minute:  5 * time.Minute,
		0:                5 * time.Minute,
	}
	for interval, want := range cases {
		if got := triggerTimeout(interval); got != want {
			t.Errorf("triggerTimeout(%v)=%v，期望 %v", interval, got, want)
		}
	}
}

func TestManualPushHandler(t *testing.T) {
	site := Site{Name: "push-site", SyncMode: "push", Bucket: "b", LocalPath: "/tmp/push-site"}
	withTestConfig(t, &Config{Sites: []Site{site, {Name: "none-site", SyncMode: "none"}}})
	t.Cleanup(func() {
		pushTriggers.Delete("push-site")
		pushStatuses.Delete("push-site")
		pushGuards.Delete("push-site")
	})

	scanned := make(chan struct{})
	RegisterPushTrigger("push-site", func() error {
		scanned <- struct{}{}
		return nil
	})

	// 第一次触发 → 202
	rr := triggerPost(t, "/api/sites/x/push", "push-site")
	if rr.Code != http.StatusAccepted {
		t.Fatalf("首次推送触发应 202，得到 %d: %s", rr.Code, rr.Body.String())
	}
	select {
	case <-scanned:
	case <-time.After(5 * time.Second):
		t.Fatal("推送闭包未执行")
	}
	waitForCondition(t, "推送轮收尾", func() bool {
		return !GetPushStatus("push-site").snapshot().Running &&
			GetPushStatus("push-site").snapshot().LastRun != ""
	})

	// 缺 X-Requested-With 头（跨站 simple request 形态）→ 403，不触发
	noHeader, err := http.NewRequest("POST", "/api/sites/x/push", nil)
	if err != nil {
		t.Fatal(err)
	}
	noHeader.SetPathValue("name", "push-site")
	noHeaderRR := httptest.NewRecorder()
	manualPushHandler(noHeaderRR, noHeader)
	if noHeaderRR.Code != http.StatusForbidden {
		t.Errorf("无 X-Requested-With 头应 403，得到 %d", noHeaderRR.Code)
	}

	// sync_mode=none → 404；未知站点 → 404
	if rr := triggerPost(t, "/api/sites/x/push", "none-site"); rr.Code != http.StatusNotFound {
		t.Errorf("sync_mode=none 触发推送应 404，得到 %d", rr.Code)
	}
	if rr := triggerPost(t, "/api/sites/x/push", "missing"); rr.Code != http.StatusNotFound {
		t.Errorf("未知站点应 404，得到 %d", rr.Code)
	}
}

func TestManualPullHandlerConflict(t *testing.T) {
	origRun := manualPullRun
	site := Site{
		Name: "pull-site", SyncMode: "bisync", Bucket: "b", LocalPath: "/tmp/pull-site",
		Pull: PullConfig{Enabled: true, Interval: time.Hour},
	}
	withTestConfig(t, &Config{Sites: []Site{site, {Name: "push-only", SyncMode: "push"}}})
	t.Cleanup(func() {
		manualPullRun = origRun
		pullStatuses.Delete("pull-site")
		pullGuards.Delete("pull-site")
	})

	block := make(chan struct{})
	manualPullRun = func(site *Site, ctx context.Context) error {
		<-block
		return nil
	}

	// 第一次触发 → 202；轮阻塞期间第二次 → 409
	if rr := triggerPost(t, "/api/sites/x/pull", "pull-site"); rr.Code != http.StatusAccepted {
		t.Fatalf("首次拉取触发应 202，得到 %d", rr.Code)
	}
	waitForCondition(t, "调和轮进入 Running", func() bool {
		return GetPullStatus("pull-site").snapshot().Running
	})
	if rr := triggerPost(t, "/api/sites/x/pull", "pull-site"); rr.Code != http.StatusConflict {
		t.Errorf("进行中再触发应 409，得到 %d: %s", rr.Code, rr.Body.String())
	}
	// push-only 站点无 pull 能力 → 404
	if rr := triggerPost(t, "/api/sites/x/pull", "push-only"); rr.Code != http.StatusNotFound {
		t.Errorf("push-only 站点拉取应 404，得到 %d", rr.Code)
	}

	// 放行后 guard 释放，可再次触发
	close(block)
	waitForCondition(t, "guard 释放", func() bool {
		return guardFor(&pullGuards, "pull-site").tryAcquire()
	})
	// 上面 tryAcquire 占住了 guard，为下一条断言放掉
	guardFor(&pullGuards, "pull-site").release()
	// 换非阻塞 fake：重触发的后台 goroutine 必须立即结束，不能落到真 runBisync。
	// fake 用 channel 自证已被执行（读 manualPullRun 发生在 goroutine 进入
	// TryStartManualPull 时）：done 关闭后 cleanup 改写 manualPullRun 才无竞态
	manualPullRunDone := make(chan struct{})
	manualPullRun = func(site *Site, ctx context.Context) error {
		defer close(manualPullRunDone)
		return nil
	}
	if rr := triggerPost(t, "/api/sites/x/pull", "pull-site"); rr.Code != http.StatusAccepted {
		t.Errorf("重试触发应 202，得到 %d", rr.Code)
	}
	<-manualPullRunDone
	waitForCondition(t, "重试轮收尾记录时间", func() bool {
		snap := GetPullStatus("pull-site").snapshot()
		return !snap.Running && snap.LastRun != ""
	})
}

func TestManualBackupHandler(t *testing.T) {
	origRun := manualBackupRun
	site := Site{
		Name: "backup-site", SyncMode: "push", Bucket: "b", LocalPath: "/tmp/backup-site",
		Backup: BackupConfig{Enabled: true, Interval: time.Hour, Retention: RetentionConfig{KeepDaily: 7}},
	}
	withTestConfig(t, &Config{Sites: []Site{site, {Name: "no-backup", SyncMode: "push"}}})
	t.Cleanup(func() {
		manualBackupRun = origRun
		backupStatuses.Delete("backup-site")
		backupGuards.Delete("backup-site")
	})

	block := make(chan struct{})
	manualBackupRun = func(site *Site, ctx context.Context) (string, error) {
		<-block
		return "fedecaf10", nil
	}

	if rr := triggerPost(t, "/api/sites/x/backup", "no-backup"); rr.Code != http.StatusNotFound {
		t.Errorf("未启用备份应 404，得到 %d", rr.Code)
	}
	if rr := triggerPost(t, "/api/sites/x/backup", "backup-site"); rr.Code != http.StatusAccepted {
		t.Fatalf("首次备份触发应 202，得到 %d", rr.Code)
	}
	waitForCondition(t, "备份轮进入 Running", func() bool {
		return GetBackupStatus("backup-site").snapshot().Running
	})
	if rr := triggerPost(t, "/api/sites/x/backup", "backup-site"); rr.Code != http.StatusConflict {
		t.Errorf("进行中再触发备份应 409，得到 %d", rr.Code)
	}
	close(block)
	waitForCondition(t, "备份轮收尾记录快照号", func() bool {
		snap := GetBackupStatus("backup-site").snapshot()
		return !snap.Running && snap.LastSnapshotID == "fedecaf10" && snap.LastSuccess != ""
	})
}

func TestSitesHandlerSanitized(t *testing.T) {
	site := Site{
		Name: "view-site", SyncMode: "bisync", Bucket: "view-bucket", BucketPath: "obsidian",
		LocalPath: "/tmp/view-site", AccessKey: "AKIAVIEWSECRET", SecretAccessKey: "TOPSECRETVALUE",
		RetireDeleted: true,
		Pull:          PullConfig{Enabled: true, Interval: 30 * time.Minute},
		Backup:        BackupConfig{Enabled: true, RepoBucket: "repo-b", Password: "SECRETPASSPHRASE", Interval: 24 * time.Hour, Retention: RetentionConfig{KeepDaily: 7}},
	}
	withTestConfig(t, &Config{
		AccessKey: "GLOBALAKIA", SecretAccessKey: "GLOBALSECRET",
		Sites: []Site{site},
	})
	t.Cleanup(func() {
		pushStatuses.Delete("view-site")
		pullStatuses.Delete("view-site")
		backupStatuses.Delete("view-site")
	})

	req, err := http.NewRequest("GET", "/api/sites", nil)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	sitesHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("sites 视图应 200，得到 %d", rr.Code)
	}
	body := rr.Body.String()

	// 脱敏硬断言：任何密钥值不得出站
	for _, secret := range []string{"AKIAVIEWSECRET", "TOPSECRETVALUE", "GLOBALAKIA", "GLOBALSECRET", "SECRETPASSPHRASE"} {
		if strings.Contains(body, secret) {
			t.Errorf("脱敏泄漏：%q 出现在响应里", secret)
		}
	}

	var parsed SitesResponse
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if len(parsed.SITES) != 1 {
		t.Fatalf("应返回 1 个站点，得到 %d", len(parsed.SITES))
	}
	view := parsed.SITES[0]
	if view.NAME != "view-site" || view.BUCKET != "view-bucket" || view.BUCKETPATH != "obsidian" ||
		view.LOCALPATH != "/tmp/view-site" || view.SYNCMODE != "bisync" || !view.RETIREDELETED {
		t.Errorf("视图字段缺失或不符: %+v", view)
	}
	if view.RETENTION == nil || view.RETENTION.KeepDaily != 7 {
		t.Errorf("保留策略未透出: %+v", view.RETENTION)
	}
	if view.PULL == nil || view.BACKUP == nil || view.PUSH == nil {
		t.Errorf("通路状态未透出: push=%v pull=%v backup=%v", view.PUSH, view.PULL, view.BACKUP)
	}
}

func TestInfoHandlerIncludesPush(t *testing.T) {
	site := Site{Name: "info-site", SyncMode: "push", Bucket: "b", LocalPath: "/tmp/info-site"}
	withTestConfig(t, &Config{Sites: []Site{site}})
	t.Cleanup(func() { pushStatuses.Delete("info-site") })

	GetPushStatus("info-site").Lock()
	GetPushStatus("info-site").Running = true
	GetPushStatus("info-site").Unlock()

	req, err := http.NewRequest("GET", "/info", nil)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	infoHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("/info 应 200，得到 %d", rr.Code)
	}
	var parsed InfoResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("/info 响应解析失败: %v", err)
	}
	snap, ok := parsed.PUSH["info-site"]
	if !ok || !snap.Running {
		t.Errorf("/info PUSH 快照缺失或状态不符: %+v", parsed.PUSH)
	}
}

// TestScheduledRunSkipsWhenManualGuardHeld 手动轮占住 guard 时，
// pull/backup 定时轮必须让路跳槽：不执行轮体（LastRun/LastError 恒空），
// 调度器本身存活（NextRun 持续排槽）
func TestScheduledRunSkipsWhenManualGuardHeld(t *testing.T) {
	// 假 restic：可执行、立即退出，只为通过 startBackupScheduler 的 LookPath 前置检查
	binDir := t.TempDir()
	resticBin := filepath.Join(binDir, "restic")
	if err := os.WriteFile(resticBin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("pull", func(t *testing.T) {
		site := Site{Name: "sched-pull", SyncMode: "bisync", Bucket: "b", LocalPath: "/tmp/sched-pull",
			Pull: PullConfig{Enabled: true, Interval: time.Second}}
		withTestConfig(t, &Config{Sites: []Site{site}})
		t.Cleanup(func() {
			pullSchedulers.Delete(site.Name)
			pullStatuses.Delete(site.Name)
			pullGuards.Delete(site.Name)
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		guard := guardFor(&pullGuards, site.Name)
		if !guard.tryAcquire() {
			t.Fatal("占 guard 失败")
		}
		t.Cleanup(guard.release)

		go site.startPullScheduler(ctx)
		waitForCondition(t, "调度器排槽", func() bool {
			return GetPullStatus(site.Name).snapshot().NextRun != ""
		})
		// interval=1s：再等 1.3s 保证至少跨过一个真实槽位
		time.Sleep(1300 * time.Millisecond)
		snap := GetPullStatus(site.Name).snapshot()
		if snap.LastRun != "" || snap.LastError != "" {
			t.Fatalf("guard 被占时定时轮不应执行轮体: %+v", snap)
		}
	})

	t.Run("backup", func(t *testing.T) {
		site := Site{Name: "sched-backup", SyncMode: "push", Bucket: "b", LocalPath: "/tmp/sched-backup",
			Backup: BackupConfig{Enabled: true, RepoBucket: "repo", Password: "p",
				ResticPath: resticBin, Interval: time.Second,
				Retention:  RetentionConfig{KeepDaily: 7}}}
		withTestConfig(t, &Config{Sites: []Site{site}})
		t.Cleanup(func() {
			backupSchedulers.Delete(site.Name)
			backupStatuses.Delete(site.Name)
			backupGuards.Delete(site.Name)
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		guard := guardFor(&backupGuards, site.Name)
		if !guard.tryAcquire() {
			t.Fatal("占 guard 失败")
		}
		t.Cleanup(guard.release)

		go site.startBackupScheduler(ctx)
		waitForCondition(t, "调度器排槽", func() bool {
			return GetBackupStatus(site.Name).snapshot().NextRun != ""
		})
		time.Sleep(1300 * time.Millisecond)
		snap := GetBackupStatus(site.Name).snapshot()
		if snap.LastRun != "" || snap.LastError != "" {
			t.Fatalf("guard 被占时定时轮不应执行轮体: %+v", snap)
		}
	})
}
