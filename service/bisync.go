package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rclone/rclone/cmd/bisync"
	"github.com/rclone/rclone/fs"
)

// PullConfig 配置 OSS→本地的反向调和通路（rclone bisync，ADR-0001~0005）。
// 与正向通路同进程同二进制运行，满足「只安装一个工具」的约束。
type PullConfig struct {
	Enabled      bool          `yaml:"enabled"`
	Interval     time.Duration `yaml:"interval"`       // 调和周期，默认 30m
	Offset       time.Duration `yaml:"offset"`         // 错峰偏移：Pro 0、Air 15m（ADR-0005）
	Resync       bool          `yaml:"resync"`         // 初始化模式：跑一轮 resync 建立快照基线
	DryRun       bool          `yaml:"dry_run"`        // 只出差异报告不动数据
	MaxDeletePct int           `yaml:"max_delete_pct"` // 单轮删除占比上限（百分比，超则中止；rclone 语义，非条数）
	Workdir      string        `yaml:"workdir"`        // bisync 快照/锁目录，绝不放 vault 内（ADR-0005）
	FilterRules  []string      `yaml:",flow"`          // 正则译不动时的手工 rclone 过滤规则兜底
}

// PullStatus 暴露到 /info 的反向通路状态
type PullStatus struct {
	sync.Mutex
	Running      bool   `json:"running"`
	LastRun      string `json:"last_run"`
	LastDuration string `json:"last_duration"`
	LastError    string `json:"last_error"`
	NextRun      string `json:"next_run"`
}

var pullStatuses sync.Map   // site.Name -> *PullStatus
var pullSchedulers sync.Map // site.Name -> 已启动标记；reload 不重启调度器，改 interval/offset 需重启服务

func GetPullStatus(siteName string) *PullStatus {
	if v, ok := pullStatuses.Load(siteName); ok {
		return v.(*PullStatus)
	}
	v, _ := pullStatuses.LoadOrStore(siteName, &PullStatus{})
	return v.(*PullStatus)
}

// regexToGlobRule 把 s3sync 的 Go 正则排除规则逐字符转译为 rclone glob：
// `.`→`?`（单字符通配，保正则语义）、`\X`→字面 X、尾部 `$` 锚丢弃
// （rclone 非 `/` 开头的 glob 本就按路径尾匹配）、字符类 [...] 原样保留。
// 量词/交替/头锚等 glob 表达不了的构造返回空串（拒绝翻译），
// 由 pull.filter_rules 手工兜底并记 warning。
// shortcut: 未处理类内取反 [^...]，现有配置未用到，遇到即拒绝翻译
func regexToGlobRule(pattern string) string {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '\\':
			if i+1 >= len(pattern) {
				return ""
			}
			i++
			b.WriteByte(pattern[i])
		case c == '[' && !inClass:
			inClass = true
			b.WriteByte(c)
		case c == '[': // 类中嵌 [
			return ""
		case c == ']' && inClass:
			inClass = false
			b.WriteByte(c)
		case inClass:
			if c == '^' { // 类内 ^ 视为取反，拒绝
				return ""
			}
			b.WriteByte(c)
		case c == '.':
			b.WriteByte('?')
		case c == '$':
			if i != len(pattern)-1 {
				return ""
			}
			// 尾锚：glob 后缀匹配语义已覆盖
		case strings.IndexByte("*+(){}|^", c) >= 0:
			return ""
		default:
			b.WriteByte(c)
		}
	}
	if inClass {
		return ""
	}
	// rclone 非 / 开头的 glob 按文件名匹配而非路径尾匹配，
	// 补 * 前缀对齐 s3sync「路径中包含即排除」的子串语义；
	// 目录规则（尾 /）由 rclone 自行展开 **，不加前缀。
	if strings.HasSuffix(b.String(), "/") {
		return b.String()
	}
	return "*" + b.String()
}

// nextSlot 返回 interval 绝对网格上 + offset 的下一个时刻。
// 两台 Mac 用相同 interval、不同 offset 即天然错峰（ADR-0005）。
func nextSlot(now time.Time, interval, offset time.Duration) time.Time {
	if interval <= 0 {
		return now
	}
	slot := now.Truncate(interval).Add(offset)
	if !slot.After(now) {
		slot = slot.Add(interval)
	}
	return slot
}

// rcloneOSSRemote 构造 OSS 的 rclone 内联连接串（无需 rclone.conf）。
// 依据 site 自身的 endpoint/凭证/存储类，Provider 固定 Alibaba。
func (site *Site) rcloneOSSRemote() string {
	params := []string{"provider=Alibaba"}
	if e := site.Endpoint; e != "" {
		params = append(params, "endpoint="+strings.TrimPrefix(strings.TrimPrefix(e, "https://"), "http://"))
	}
	if site.BucketRegion != "" {
		params = append(params, "region="+site.BucketRegion)
	}
	if site.AccessKey != "" {
		params = append(params, "access_key_id="+site.AccessKey)
	}
	if site.SecretAccessKey != "" {
		params = append(params, "secret_access_key="+site.SecretAccessKey)
	}
	if site.StorageClass != "" {
		params = append(params, "storage_class="+site.StorageClass)
	}
	root := site.Bucket
	if site.BucketPath != "" {
		root += "/" + site.BucketPath
	}
	return ":s3," + strings.Join(params, ",") + ":" + root
}

// writeFilterFile 生成 bisync 用的过滤规则文件。
// s3sync 侧排除的文件必须同样不被 bisync 管理，否则会出现
// 「一边传、一边拉」的错位（运维文档 2026-12-11 已踩过）。
func (site *Site) writeFilterFile() (string, error) {
	rulesPath := filepath.Join(site.Pull.Workdir, "filter.txt")
	var b strings.Builder
	for _, ex := range site.Exclusions {
		glob := regexToGlobRule(ex)
		if glob == "" {
			logger.Warningf("site %s: 排除规则 %q 无法自动转译为 rclone glob，请在 pull.filter_rules 手工兜底", site.Name, ex)
			continue
		}
		b.WriteString("- " + glob + "\n")
	}
	for _, rule := range site.Pull.FilterRules {
		b.WriteString(strings.TrimRight(rule, "\n") + "\n")
	}
	if err := os.MkdirAll(site.Pull.Workdir, 0o700); err != nil {
		return "", fmt.Errorf("创建 bisync workdir 失败: %w", err)
	}
	if err := os.WriteFile(rulesPath, []byte(b.String()), 0o600); err != nil {
		return "", fmt.Errorf("写过滤规则文件失败: %w", err)
	}
	return rulesPath, nil
}

// runBisync 跑一轮双向调和。fs1=本地 vault，fs2=OSS。
// 冲突 newer 胜 + 输家留 .conflictN 副本（ADR-0004）；
// 删除传播受 max_delete_pct 百分比护栏（ADR-0003）；
// resync 模式用于首轮建基线，单侧独有文件双向补齐（ADR-0005）。
func (site *Site) runBisync(parent context.Context) error {
	// MaxDelete/DryRun 经 fs ctx 配置传入（bisync.applyContext 从 ctx 读取）
	ctx, ci := fs.AddConfig(parent)
	ci.DryRun = site.Pull.DryRun
	ci.MaxDelete = int64(site.Pull.MaxDeletePct)

	fsLocal, err := fs.NewFs(ctx, site.LocalPath)
	if err != nil {
		return fmt.Errorf("本地 fs 构建失败 %s: %w", site.LocalPath, err)
	}
	fsOSS, err := fs.NewFs(ctx, site.rcloneOSSRemote())
	if err != nil {
		return fmt.Errorf("OSS fs 构建失败: %w", err)
	}

	filtersFile, err := site.writeFilterFile()
	if err != nil {
		return err
	}

	opt := &bisync.Options{
		Resync:             site.Pull.Resync,
		ResyncMode:         bisync.PreferNewer,
		ConflictResolve:    bisync.PreferNewer,
		ConflictLoser:      bisync.ConflictLoserNumber,
		MaxDelete:          site.Pull.MaxDeletePct,
		DryRun:             site.Pull.DryRun,
		Workdir:            site.Pull.Workdir,
		FiltersFile:        filtersFile,
		CreateEmptySrcDirs: true,
		Resilient:          true, // 单文件失败不中止整轮
	}

	return bisync.Bisync(ctx, fsLocal, fsOSS, opt)
}

// startPullScheduler 每错峰槽位跑一轮调和，单 goroutine 天然不重叠。
// reload 时同名站点不二启；调整 interval/offset 需重启服务。
func (site *Site) startPullScheduler(parent context.Context) {
	if _, already := pullSchedulers.LoadOrStore(site.Name, true); already {
		return
	}
	interval := site.Pull.Interval
	go func() {
		status := GetPullStatus(site.Name)
		for {
			slot := nextSlot(time.Now(), interval, site.Pull.Offset)
			status.Lock()
			status.NextRun = slot.Format(time.RFC3339)
			status.Unlock()

			// 留 1 分钟余量，不足则至少 5 分钟
			timeout := interval - time.Minute
			if timeout < 5*time.Minute {
				timeout = 5 * time.Minute
			}
			timer := time.NewTimer(time.Until(slot))
			select {
			case <-parent.Done():
				timer.Stop()
				return
			case <-timer.C:
			}

			ctx, cancel := context.WithTimeout(parent, timeout)
			started := time.Now()
			status.Lock()
			status.Running = true
			status.LastRun = started.Format(time.RFC3339)
			status.Unlock()
			err := site.runBisync(ctx)
			cancel()
			status.Lock()
			status.Running = false
			status.LastDuration = time.Since(started).Round(time.Second).String()
			if err != nil {
				status.LastError = err.Error()
				logger.Errorf("site %s: bisync 本轮失败: %v", site.Name, err)
			} else {
				status.LastError = ""
				logger.Infof("site %s: bisync 本轮完成, 耗时 %s", site.Name, status.LastDuration)
			}
			status.Unlock()
		}
	}()
}
