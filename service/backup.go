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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsCfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// BackupConfig 配置 restic 快照备份通路（PRD: GitHub issue #9）。
// 备份仓库与同步镜像物理隔离（独立桶）；密码与对象存储凭据仅经
// 环境变量传给 restic 子进程，绝不进 argv（防 ps 与错误日志泄漏）。
type BackupConfig struct {
	Enabled       bool            `yaml:"enabled"`
	RepoBucket    string          `yaml:"repo_bucket"`   // restic 仓库所在桶，须独立于同步桶
	RepoEndpoint  string          `yaml:"repo_endpoint"` // 对象存储端点（如 OSS https://oss-cn-xx.aliyuncs.com）
	RepoPrefix    string          `yaml:"repo_prefix"`   // 仓库在桶内前缀，默认根
	Password      string          `yaml:"password"`      // restic 仓库密码，仅走环境变量
	Interval      time.Duration   `yaml:"interval"`      // 备份轮周期，默认 24h
	Offset        time.Duration   `yaml:"offset"`        // 调度错峰偏移（复用 nextSlot 绝对网格）
	Retention     RetentionConfig `yaml:"retention"`
	PruneInterval time.Duration   `yaml:"prune_interval"` // prune 周期，默认 168h
	CheckInterval time.Duration   `yaml:"check_interval"` // check 周期，默认 168h
	ResticPath    string          `yaml:"restic_path"`    // restic 二进制，PATH 名或绝对路径，默认 restic
}

// RetentionConfig restic forget 保留策略（--keep-* 系列）。
// 零值字段不传对应 --keep 参数，全零 = 不做 forget 清理。
type RetentionConfig struct {
	KeepDaily   int `yaml:"keep_daily"`
	KeepWeekly  int `yaml:"keep_weekly"`
	KeepMonthly int `yaml:"keep_monthly"`
}

// BackupStatus 暴露备份轮状态（/info 消费在切片④）
type BackupStatus struct {
	sync.Mutex
	Running        bool   `json:"running"`
	LastRun        string `json:"last_run"`
	LastDuration   string `json:"last_duration"`
	LastError      string `json:"last_error"`
	NextRun        string `json:"next_run"`
	LastSuccess    string `json:"last_success"`
	LastSnapshotID string `json:"last_snapshot_id"`
}

// BackupStatusSnapshot 是持锁拷贝出的只读快照，供 /info 无锁序列化
type BackupStatusSnapshot struct {
	Running        bool   `json:"running"`
	LastRun        string `json:"last_run"`
	LastDuration   string `json:"last_duration"`
	LastError      string `json:"last_error"`
	NextRun        string `json:"next_run"`
	LastSuccess    string `json:"last_success"`
	LastSnapshotID string `json:"last_snapshot_id"`
}

func (s *BackupStatus) snapshot() BackupStatusSnapshot {
	s.Lock()
	defer s.Unlock()
	return BackupStatusSnapshot{
		Running:        s.Running,
		LastRun:        s.LastRun,
		LastDuration:   s.LastDuration,
		LastError:      s.LastError,
		NextRun:        s.NextRun,
		LastSuccess:    s.LastSuccess,
		LastSnapshotID: s.LastSnapshotID,
	}
}

var backupStatuses sync.Map   // site.Name -> *BackupStatus
var backupSchedulers sync.Map // site.Name -> 已启动标记；与 pull 同限制：reload 后 backup 配置沿用旧值，改动需重启服务

func GetBackupStatus(siteName string) *BackupStatus {
	if v, ok := backupStatuses.Load(siteName); ok {
		return v.(*BackupStatus)
	}
	v, _ := backupStatuses.LoadOrStore(siteName, &BackupStatus{})
	return v.(*BackupStatus)
}

// backupErrorInc 备份通路失败计数（scope=backup；仓库桶三件套入标签，
// 与同步桶的 local/cloud scope 区分，告警可按桶分面）
func (site *Site) backupErrorInc() {
	errorsMetric.WithLabelValues(site.LocalPath, site.Backup.RepoBucket, site.Backup.RepoPrefix, site.Name, "backup").Inc()
}

// markBackupSuccess 更新最近一次成功备份的时间戳 gauge
func (site *Site) markBackupSuccess() {
	lastBackupSuccessMetric.WithLabelValues(site.LocalPath, site.Name).SetToCurrentTime()
}

// resticRepository 构造 restic S3 backend 仓库地址 s3:https://<endpoint>/<bucket>[/<prefix>]。
// endpoint 缺 scheme 时补 https://（与 rclone remote 的处理口径一致）。
func (site *Site) resticRepository() string {
	endpoint := site.Backup.RepoEndpoint
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "https://" + endpoint
	}
	repo := fmt.Sprintf("s3:%s/%s", strings.TrimSuffix(endpoint, "/"), site.Backup.RepoBucket)
	if p := strings.Trim(site.Backup.RepoPrefix, "/"); p != "" {
		repo += "/" + p
	}
	return repo
}

// backupEnv 构造子进程环境变量：仓库地址、密码、对象存储凭据全走 env。
// 凭据复用站点级 AK/SK（setDefaults 已继承全局默认值）；备份桶跨账号
// 需独立凭据时，将来给 BackupConfig 加字段，本函数是唯一改动点。
func (site *Site) backupEnv() []string {
	return []string{
		"RESTIC_REPOSITORY=" + site.resticRepository(),
		"RESTIC_PASSWORD=" + site.Backup.Password,
		"AWS_ACCESS_KEY_ID=" + site.AccessKey,
		"AWS_SECRET_ACCESS_KEY=" + site.SecretAccessKey,
	}
}

// backupExcludes 把站点排除正则译成 restic glob（复用 regexToGlobRule）。
// 译不动记 warning 并继续：备份是单向安全方向，多备无损失——与 pull 的
// 「拒绝翻译」策略相反（pull 双向，多删危险）。
func (site *Site) backupExcludes() []string {
	var globs []string
	for _, re := range site.Exclusions {
		glob := regexToGlobRule(re)
		if glob == "" {
			logger.Warningf("site %s: 排除规则 %q 译不动 restic glob，备份将包含该匹配（宁多勿漏）", site.Name, re)
			continue
		}
		globs = append(globs, glob)
	}
	return globs
}

// backupArgs 按操作构造 argv（纯函数，argv 零密钥）。
// forget 在 retention 全零时返回 nil，调用方跳过该操作。
func (site *Site) backupArgs(op string) []string {
	switch op {
	case "init":
		return []string{"init"}
	case "snapshots":
		return []string{"snapshots", "--json", "--tag", site.Name}
	case "backup":
		argv := []string{"backup", "--json", "--tag", site.Name, site.LocalPath}
		for _, glob := range site.backupExcludes() {
			argv = append(argv, "--exclude", glob)
		}
		return argv
	case "forget":
		r := site.Backup.Retention
		if r.KeepDaily <= 0 && r.KeepWeekly <= 0 && r.KeepMonthly <= 0 {
			return nil
		}
		argv := []string{"forget", "--tag", site.Name}
		for _, kv := range []struct {
			n int
			s string
		}{{r.KeepDaily, "--keep-daily"}, {r.KeepWeekly, "--keep-weekly"}, {r.KeepMonthly, "--keep-monthly"}} {
			if kv.n > 0 {
				argv = append(argv, kv.s, fmt.Sprintf("%d", kv.n))
			}
		}
		return argv
	case "prune":
		return []string{"prune"}
	case "check":
		return []string{"check"}
	}
	return nil
}

// runRestic 执行一次 restic 子进程。ctx 取消先发 SIGTERM（restic 优雅
// 退出清锁），WaitDelay 后仍存活则强杀（exec 库自动 Kill）。
func (site *Site) runRestic(ctx context.Context, argv []string) (string, error) {
	cmd := exec.CommandContext(ctx, site.Backup.ResticPath, argv...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second
	cmd.Env = append(os.Environ(), site.backupEnv()...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(stderr.String())
		// 只留尾部防刷屏；错误信息不含 env 密钥（restic 不回显密码）
		if len(tail) > 500 {
			tail = tail[len(tail)-500:]
		}
		return stdout.String(), fmt.Errorf("restic %s 失败: %v: %s", argv[0], err, tail)
	}
	return stdout.String(), nil
}

// parseSnapshotID 从 restic backup --json 的 JSONL 输出提取 summary 行的
// snapshot_id。解析不出返回空串（轮仍算成功，只是状态里无快照 ID）。
func parseSnapshotID(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg struct {
			MessageType string `json:"message_type"`
			SnapshotID  string `json:"snapshot_id"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if msg.MessageType == "summary" && msg.SnapshotID != "" {
			return msg.SnapshotID
		}
	}
	return ""
}

// runBackupCycle 单轮备份：仓库幂等探测/初始化 → backup（解析快照 ID）→
// forget（按保留策略，全零跳过）。返回快照 ID。prune/check 到期补跑由
// 调度器负责（同轮串行，避免与 backup 争抢资源）。
// backupRepoMetadata 是写进备份桶的恢复映射资料：只含定位/恢复所需信息，
// 绝不写仓库密码与 AK/SK（密码丢失才是仓库不可恢复的唯一前提）。
type backupRepoMetadata struct {
	SiteName         string   `json:"site_name"`
	LocalPath        string   `json:"local_path"`
	SyncMode         string   `json:"sync_mode"`
	ResticRepository string   `json:"restic_repository"`
	RepoEndpoint     string   `json:"repo_endpoint"`
	RepoBucket       string   `json:"repo_bucket"`
	RepoPrefix       string   `json:"repo_prefix"`
	Exclusions       []string `json:"exclusions,omitempty"`
	RestoreHint      string   `json:"restore_hint"`
	UpdatedAt        string   `json:"updated_at"`
}

const backupMetaDir = "s3sync-backup-meta"

// backupMetaKey 把站点名归一成桶内对象 key：放在桶根独立目录下，
// 恢复者无需先知道站点名/前缀，列举该目录即可看到全部备份站点。
func backupMetaKey(siteName string) string {
	safe := strings.ReplaceAll(strings.ReplaceAll(siteName, "/", "_"), ":", "_")
	return backupMetaDir + "/" + safe + ".json"
}

func (site *Site) backupMetadata() backupRepoMetadata {
	return backupRepoMetadata{
		SiteName:         site.Name,
		LocalPath:        site.LocalPath,
		SyncMode:         site.SyncMode,
		ResticRepository: site.resticRepository(),
		RepoEndpoint:     site.Backup.RepoEndpoint,
		RepoBucket:       site.Backup.RepoBucket,
		RepoPrefix:       site.Backup.RepoPrefix,
		Exclusions:       append([]string(nil), site.Exclusions...),
		RestoreHint:      "restic snapshots --tag <site_name> 选快照；restic restore <snapshot_id> --target <临时目录>；密码与 AK/SK 不随本文件保存，须离线另取",
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339),
	}
}

// putBackupMetadata 是测试可替换的写对象入口（默认走对象存储 SDK）。
var putBackupMetadata = func(ctx context.Context, site *Site, body []byte) error {
	endpoint := site.Backup.RepoEndpoint
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	region := site.BucketRegion
	if region == "" {
		region = "us-east-1"
	}
	cfg, err := awsCfg.LoadDefaultConfig(ctx, awsCfg.WithRegion(region))
	if err != nil {
		return err
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(u.String())
		if site.AccessKey != "" && site.SecretAccessKey != "" {
			o.Credentials = aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(site.AccessKey, site.SecretAccessKey, ""))
		}
		o.RetryMaxAttempts = site.S3OpsRetries
	})
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(site.Backup.RepoBucket),
		Key:           aws.String(backupMetaKey(site.Name)),
		Body:          bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))),
		ContentType:   aws.String("application/json"),
	})
	return err
}

// uploadBackupMetadata 在快照成功后写恢复映射资料；失败只告警不判备份失败
// （快照已落地，下轮重试）。
func (site *Site) uploadBackupMetadata(ctx context.Context) {
	body, err := json.MarshalIndent(site.backupMetadata(), "", "  ")
	if err != nil {
		logger.Warningf("site %s: 序列化备份映射资料失败: %v", site.Name, err)
		return
	}
	if err := putBackupMetadata(ctx, site, body); err != nil {
		logger.Warningf("site %s: 写备份映射资料失败（快照不受影响，下轮重试）: %v", site.Name, err)
	}
}

func (site *Site) runBackupCycle(ctx context.Context) (string, error) {
	// 仓库幂等：snapshots 探测失败（仓库不存在/锁不可读）→ init
	if _, err := site.runRestic(ctx, site.backupArgs("snapshots")); err != nil {
		logger.Infof("site %s: restic 仓库不存在，尝试初始化: %v", site.Name, err)
		if _, err := site.runRestic(ctx, site.backupArgs("init")); err != nil {
			site.backupErrorInc()
			return "", fmt.Errorf("仓库初始化失败: %w", err)
		}
	}
	out, err := site.runRestic(ctx, site.backupArgs("backup"))
	if err != nil {
		site.backupErrorInc()
		return "", err
	}
	sid := parseSnapshotID(out)
	site.uploadBackupMetadata(ctx)

	// forget 失败不判整轮失败：快照已落地，保留策略下轮重试即可
	if argv := site.backupArgs("forget"); argv != nil {
		if _, err := site.runRestic(ctx, argv); err != nil {
			site.backupErrorInc()
			logger.Warningf("site %s: forget 本轮失败（快照不受影响）: %v", site.Name, err)
		}
	}
	return sid, nil
}

// startBackupScheduler 启动站点备份调度（nextSlot 绝对网格 + offset 错峰，
// 与 pull 同构）。站点内单 flight：上轮未完则跳过本轮并告警。
// prune/check 按到期补跑（lastPruneAt/lastCheckAt 内存计时，重启后重新计）。
func (site *Site) startBackupScheduler(parent context.Context) {
	if _, already := backupSchedulers.LoadOrStore(site.Name, true); already {
		return
	}
	// restic 二进制可用性（PRD 故事 19）：启动即报清晰错误，不等首轮。
	// 单站点配置错误只禁用该站点备份，不杀整个多站点服务
	if _, err := exec.LookPath(site.Backup.ResticPath); err != nil {
		backupSchedulers.Delete(site.Name) // 允许修配置重启后重试
		status := GetBackupStatus(site.Name)
		msg := fmt.Sprintf("restic 二进制不可用（backup.restic_path=%q）: %v", site.Backup.ResticPath, err)
		status.Lock()
		status.LastError = msg
		status.Unlock()
		site.backupErrorInc()
		logger.Errorf("site %s: %s", site.Name, msg)
		return
	}
	go func() {
		status := GetBackupStatus(site.Name)
		var lastPruneAt, lastCheckAt time.Time
		for {
			interval := site.Backup.Interval
			slot := nextSlot(time.Now(), interval, site.Backup.Offset)
			status.Lock()
			status.NextRun = slot.Format(time.RFC3339)
			status.Unlock()

			// 轮预算 = interval - 1m，不足则 5m（与 pull 同口径）
			timeout := interval - time.Minute
			if timeout < 5*time.Minute {
				timeout = 5 * time.Minute
			}
			timer := time.NewTimer(time.Duration(slot.Sub(time.Now())))
			select {
			case <-parent.Done():
				timer.Stop()
				return
			case <-timer.C:
			}

			// 单 flight：上轮未完（Running）则跳过本轮
			status.Lock()
			if status.Running {
				status.Unlock()
				logger.Warningf("site %s: 上轮备份未完成，跳过本轮（slot %s）", site.Name, slot.Format(time.RFC3339))
				continue
			}
			status.Unlock()
			// 与手动备份轮共用 guard：手动轮进行中则定时轮让路跳过本槽
			guard := guardFor(&backupGuards, site.Name)
			if !guard.tryAcquire() {
				logger.Warningf("site %s: 手动备份轮进行中，定时轮跳过本槽（slot %s）", site.Name, slot.Format(time.RFC3339))
				continue
			}
			status.Lock()
			status.Running = true
			status.LastRun = time.Now().Format(time.RFC3339)
			status.Unlock()

			ctx, cancel := context.WithTimeout(parent, timeout)
			started := time.Now()
			sid, err := site.runBackupCycle(ctx)
			cancel()
			guard.release()
			status.Lock()
			status.Running = false
			status.LastDuration = time.Since(started).Round(time.Second).String()
			if err != nil {
				status.LastError = err.Error()
				logger.Errorf("site %s: 备份本轮失败: %v", site.Name, err)
			} else {
				status.LastError = ""
				status.LastSnapshotID = sid
				status.LastSuccess = started.Format(time.RFC3339)
				site.markBackupSuccess()
				logger.Infof("site %s: 备份本轮完成 snapshot=%s, 耗时 %s", site.Name, sid, status.LastDuration)
			}
			status.Unlock()

			// prune/check 到期补跑：只在备份成功后，同轮串行
			if err == nil {
				if time.Since(lastPruneAt) >= site.Backup.PruneInterval {
					pctx, pcancel := context.WithTimeout(parent, timeout)
					_, perr := site.runRestic(pctx, site.backupArgs("prune"))
					pcancel()
					if perr != nil {
						site.backupErrorInc()
						logger.Warningf("site %s: prune 失败（下轮重试）: %v", site.Name, perr)
					} else {
						lastPruneAt = time.Now()
					}
				}
				if time.Since(lastCheckAt) >= site.Backup.CheckInterval {
					cctx, ccancel := context.WithTimeout(parent, timeout)
					_, cerr := site.runRestic(cctx, site.backupArgs("check"))
					ccancel()
					if cerr != nil {
						site.backupErrorInc()
						logger.Warningf("site %s: check 失败（下轮重试）: %v", site.Name, cerr)
					} else {
						lastCheckAt = time.Now()
					}
				}
			}
		}
	}()
}
