package service

import (
	"context"
	"crypto/sha1"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	// rclone 后端经 init() 向 fs.Registry 自注册，库模式必须显式链入，
	// 否则 fs.NewFs 运行时报 didn't find backend（编译期不可见）。
	_ "github.com/rclone/rclone/backend/local"
	_ "github.com/rclone/rclone/backend/s3"

	"github.com/rclone/rclone/cmd/bisync"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
)

// PullConfig 配置 OSS→本地的反向调和通路（rclone bisync，ADR-0001~0005）。
// 与正向通路同进程同二进制运行，满足「只安装一个工具」的约束。
type PullConfig struct {
	Enabled      bool          `yaml:"enabled"`
	Interval     time.Duration `yaml:"interval"`          // 调和周期，默认 30m
	Offset       time.Duration `yaml:"offset"`            // 错峰偏移：Pro 0、Air 15m（ADR-0005）
	Resync       bool          `yaml:"resync"`            // 初始化模式：跑一轮 resync 建立快照基线
	DryRun       bool          `yaml:"dry_run"`           // 只出差异报告不动数据
	MaxDeletePct int           `yaml:"max_delete_pct"`    // 单轮删除占比上限（百分比，超则中止；rclone 语义，非条数）
	Workdir      string        `yaml:"workdir"`           // bisync 快照/锁目录，绝不放 vault 内（ADR-0005）
	FilterRules  []string      `yaml:"filter_rules,flow"` // 正则译不动时的手工 rclone 过滤规则兜底
	// 三态：nil=未配置（setDefaults 归一为默认激进档）；true=激进；false=保守档
	// （每对象 1 次 HEAD 拿真实 mtime）。spec: docs/specs/2026-12-12-pull-use-server-mod-time.md
	UseServerModTime *bool `yaml:"use_server_mod_time"`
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

// PullStatusSnapshot 是持锁拷贝出的只读快照，供 /info 无锁序列化
type PullStatusSnapshot struct {
	Running      bool   `json:"running"`
	LastRun      string `json:"last_run"`
	LastDuration string `json:"last_duration"`
	LastError    string `json:"last_error"`
	NextRun      string `json:"next_run"`
}

func (s *PullStatus) snapshot() PullStatusSnapshot {
	s.Lock()
	defer s.Unlock()
	return PullStatusSnapshot{
		Running:      s.Running,
		LastRun:      s.LastRun,
		LastDuration: s.LastDuration,
		LastError:    s.LastError,
		NextRun:      s.NextRun,
	}
}

var pullStatuses sync.Map   // site.Name -> *PullStatus
var pullSchedulers sync.Map // site.Name -> 已启动标记；调度器捕获整个 *Site，reload 后 pull 配置（含凭证/排除规则/interval）全部沿用旧值，改动需重启服务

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
		case strings.IndexByte("*+(){}|^?", c) >= 0:
			// `?` 是正则「前一项可选」量词，译成 glob 会变成「任意单字符」，
			// 语义放宽而非等价，一律拒绝翻译（glob 的 ? 只作为 . 的输出出现）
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

// rcloneRemoteName 返回本站点独占的 rclone 命名 remote。
// 名字只含字母数字与下划线，尾部带站点名哈希保证唯一。
func (site *Site) rcloneRemoteName() string {
	var b strings.Builder
	for _, r := range site.Name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	sum := sha1.Sum([]byte(site.Name))
	return fmt.Sprintf("s3sync_%s_%x", b.String(), sum[:4])
}

// configureRcloneRemote 把站点参数写成 RCLONE_CONFIG_<NAME>_* 环境变量，
// 返回远端地址 "name:<bucket>/<path>"。
//
// 刻意不用「内联连接串」（:s3,access_key_id=...,secret_access_key=...:bucket）：
// rclone 会把连接串写进错误信息、stderr 日志与 workdir 快照/锁文件名，
// 而 /info 未鉴权暴露 LastError —— 凭证会随任一条路径外泄。
// 命名 remote 的 f.Name() 只是名字，三条泄漏路径同时关闭。
// rclone 的 config.GetValue 优先读环境变量，库模式下无需 rclone.conf。
func (site *Site) configureRcloneRemote() string {
	name := site.rcloneRemoteName()
	prefix := "RCLONE_CONFIG_" + strings.ToUpper(name) + "_"
	set := func(key, val string) {
		if val != "" {
			os.Setenv(prefix+key, val)
		}
	}
	set("TYPE", "s3")
	set("PROVIDER", "Alibaba")
	set("ENDPOINT", strings.TrimPrefix(strings.TrimPrefix(site.Endpoint, "https://"), "http://"))
	set("REGION", site.BucketRegion)
	set("ACCESS_KEY_ID", site.AccessKey)
	set("SECRET_ACCESS_KEY", site.SecretAccessKey)
	set("STORAGE_CLASS", site.StorageClass)
	// ETag 门对齐（OWN-4）：rclone s3 默认 UploadCutoff=200Mi，≤200MB 走单次
	// PUT，远端 ETag 无 "-N" 后缀；watcher 侧 CompareChecksum（local.go）按
	// 16MB 阈值算分片 ETag，对 16~200MB 文件恒失配 → 大文件（.git packfile）
	// 反复重传、对端重复下载。两个值必须与 local.go 的
	// uploadMultipartThreshold/uploadPartSizeBytes 成对，任一侧单独改动即失配。
	set("UPLOAD_CUTOFF", "16Mi")
	set("CHUNK_SIZE", "5Mi")

	root := site.Bucket
	if site.BucketPath != "" {
		root += "/" + site.BucketPath
	}
	return name + ":" + root
}

// writeFilterFile 生成 bisync 用的过滤规则文件。
// s3sync 侧排除的文件必须同样不被 bisync 管理，否则会出现
// 「一边传、一边拉」的错位（运维文档 2026-12-11 已踩过）。
// 规则顺序：手工规则 → 排除 → 包含 → `- *`（rclone 首条匹配优先）。
func (site *Site) writeFilterFile() (string, error) {
	rulesPath := filepath.Join(site.Pull.Workdir, "filter.txt")
	var b strings.Builder

	for _, rule := range site.Pull.FilterRules {
		b.WriteString(strings.TrimRight(rule, "\n") + "\n")
	}
	for _, ex := range site.Exclusions {
		glob := regexToGlobRule(ex)
		if glob == "" {
			logger.Warningf("site %s: 排除规则 %q 无法自动转译为 rclone glob，请在 pull.filter_rules 手工兜底", site.Name, ex)
			continue
		}
		b.WriteString("- " + glob + "\n")
	}

	// 包含规则收窄到默认值之外时，bisync 必须同样收窄，否则会把
	// 正向通路刻意排除在云端的目录上传、把远端同类文件拉回本地。
	if !isDefaultInclusions(site.Inclusions) {
		var inc strings.Builder
		ok := true
		for _, in := range site.Inclusions {
			glob := regexToGlobRule(in)
			if glob == "" {
				logger.Warningf("site %s: 包含规则 %q 无法自动转译为 rclone glob，本轮退回仅按排除规则过滤（请用 pull.filter_rules 手工兜底）", site.Name, in)
				ok = false
				break
			}
			inc.WriteString("+ " + glob + "\n")
		}
		if ok {
			b.WriteString(inc.String())
			b.WriteString("- *\n") // 不在包含集合内的一律不参与双向调和
		}
	}

	if err := os.MkdirAll(site.Pull.Workdir, 0o700); err != nil {
		return "", fmt.Errorf("创建 bisync workdir 失败: %w", err)
	}
	if err := os.WriteFile(rulesPath, []byte(b.String()), 0o600); err != nil {
		return "", fmt.Errorf("写过滤规则文件失败: %w", err)
	}
	return rulesPath, nil
}

// isDefaultInclusions 判断包含规则是否等价于「全包含」默认值
func isDefaultInclusions(inclusions []string) bool {
	return len(inclusions) == 0 || (len(inclusions) == 1 && inclusions[0] == ".*")
}

// applyBisyncCtxOverrides 把站点策略写进 rclone ctx 配置（纯赋值，便于单测）。
// bisync.applyContext 与 march 在运行期从 ctx 读取这些字段。
func applyBisyncCtxOverrides(ci *fs.ConfigInfo, site *Site) {
	ci.DryRun = site.Pull.DryRun
	ci.MaxDelete = int64(site.Pull.MaxDeletePct)

	// UseListR（--fast-list 的库模式等价，OWN-4 费用主因修复）：march 默认
	// 逐目录 LIST（delimiter 游走，vault 目录树实测 ≈4900 次/轮），OSS 端
	// GetBucket 读请求与 listing 响应体外网流出双向计费——双 Mac 5 分钟一轮
	// 实测 ≈283 万 GetBucket/天 + ≈16GB/天 listing 流出，是账单 60-70 倍的
	// 主因。ListR 走递归分页（95k 对象 ≈96 次/轮），请求数降 ~50 倍。
	ci.UseListR = true

	// UseServerModTime 默认激进档（setDefaults 归一，2026-12-12 owner 拍板
	// 反转 ADR-0005 保守结论）：信 listing 的 LastModified 当 mtime，省掉每
	// 对象 1 次 HEAD。代价：LastModified 是上传时刻非真实 mtime，本服务上传
	// 的对象（带 mtime 元数据，见 s3.go mtimeMetadata）可能「上传时刻 > 本地
	// 真实修改时刻」误判（输家留 .conflictN 副本兜底）——需规避此类误判的
	// 站点显式 false 退保守档，按真实 mtime 裁决；异构上传（手机/owncloud
	// 不写元数据）两档都回落 LastModified，保守档对其无精度增益
	// （审查修正 2026-12-12，rclone v1.76.1 源码验证）。
	// 档位切换使 .lst 快照 mtime 语义失配，切换后首轮须 resync 重建基线。
	// nil 守卫：setDefaults 归一后生产路径恒非 nil，此处兜底绕过 setDefaults 的
	// 未来调用方（测试/新端点直接构造 Site），防无 recover 的调度 goroutine panic 整个进程
	usmt := true
	if site.Pull.UseServerModTime != nil {
		usmt = *site.Pull.UseServerModTime
	}
	ci.UseServerModTime = usmt
}

// runBisync 跑一轮双向调和。fs1=本地 vault，fs2=OSS。
// 冲突 newer 胜 + 输家留 .conflictN 副本（ADR-0004）；
// 删除传播受 max_delete_pct 百分比护栏（ADR-0003）；
// resync 模式用于首轮建基线，单侧独有文件双向补齐（ADR-0005）。
func (site *Site) runBisync(parent context.Context) error {
	bridgeRcloneLogger()
	// LocalPath 为空时 rclone 会把「进程工作目录」当成本地端，
	// resync 会把整个桶写进 CWD（LaunchAgent 下可能是 / 或 $HOME）。
	if site.LocalPath == "" || !filepath.IsAbs(site.LocalPath) {
		return fmt.Errorf("pull.enabled 要求 local_path 为绝对路径，当前为 %q", site.LocalPath)
	}
	if st, err := os.Stat(site.LocalPath); err != nil || !st.IsDir() {
		return fmt.Errorf("local_path 不存在或不是目录: %s", site.LocalPath)
	}

	// MaxDelete/DryRun 经 fs ctx 配置传入（bisync.applyContext 从 ctx 读取并覆盖 Options 字段）
	ctx, ci := fs.AddConfig(parent)
	applyBisyncCtxOverrides(ci, site)

	fsLocal, err := fs.NewFs(ctx, site.LocalPath)
	if err != nil {
		return fmt.Errorf("本地 fs 构建失败 %s: %w", site.LocalPath, err)
	}
	fsOSS, err := fs.NewFs(ctx, site.configureRcloneRemote())
	if err != nil {
		return fmt.Errorf("OSS fs 构建失败: %w", err)
	}

	filtersFile, err := site.writeFilterFile()
	if err != nil {
		return err
	}

	// 轮末必须重置 rclone 进程级统计，否则线性泄漏（#11/#12）：
	// bisync 的 march 阶段给每个被 list 的文件/目录建一个进度显示用的
	// checking Transfer（ForObject/ForDir → StatsInfo.AddTransfer），全部
	// append 进 GlobalStats().startedTransfers；fastCopy 又对该单例设
	// SetMaxCompletedTransfers(-1)（graceful shutdown 留全量清单）使
	// PruneTransfers 永久失效且轮末不复位——库模式长驻进程实测 ≈8MB/轮
	// 线性累积（6.5h/95 轮 ≈ 776MB live heap）。ResetCounters 无条件
	// 置空 startedTransfers；maxCompletedTransfers 恢复包默认值，防 bisync
	// 之外的路径再踩 -1 陷阱。
	defer resetRcloneGlobalStats()

	runErr := func() error {
		roundRcloneMsgs.reset()
		return bisync.Bisync(ctx, fsLocal, fsOSS, site.bisyncOptions(filtersFile))
	}()

	// 自动兜底（issue #17）：一轮被打断会把 workdir 的基线写坏，之后每轮都在
	// 1s 内以 "cannot find prior Path1 or Path2 listings" 失败，同步永久停摆，
	// 直到人工 resync。filters 文件与基线不一致（config 改动过滤规则）是同类
	// 临界错误——rclone 同样只反复要求 "must run --resync"，永不自愈
	// （2026-12-21 实测停摆 3 天）。这里检出该类状态就地重跑一次带 Resync 的
	// 基线重建——全量基线（95k 对象实测 55s）远低于停摆代价。
	if autoResyncNeeded(runErr, ctx.Err(), roundRcloneMsgs.sawResyncRequired()) {
		logger.Warningf("site %s: 检出 bisync 基线需重建（rclone 明确要求 resync：%s），自动执行一次 resync（issue #17 兜底）",
			site.Name, roundRcloneMsgs.lastSeen())
		roundRcloneMsgs.reset()
		retryOpt := site.bisyncOptions(filtersFile)
		retryOpt.Resync = true
		if retryErr := bisync.Bisync(ctx, fsLocal, fsOSS, retryOpt); retryErr != nil {
			return fmt.Errorf("基线需重建后自动 resync 仍失败: %w", retryErr)
		}
		logger.Infof("site %s: 自动 resync 兜底成功，基线已重建", site.Name)
		return nil
	}
	// 超时/取消打断的轮次要在 last_error 里说人话：用户看到的 "bisync aborted"
	// 不足以判断「下一轮要不要人工 resync」，而本项目多数情况下会自动兜底。
	if runErr != nil && ctx.Err() != nil {
		return fmt.Errorf("本轮被超时/取消打断（%v），基线可能已损；下一轮若检出基线需重建将自动 resync: %w", ctx.Err(), runErr)
	}
	return runErr
}

// resetRcloneGlobalStats 清空进程级 rclone 统计并恢复裁剪配置。
// 必须在每轮 bisync 结束（含出错路径）后调用。
func resetRcloneGlobalStats() {
	gs := accounting.GlobalStats()
	gs.ResetCounters()
	gs.SetMaxCompletedTransfers(accounting.MaxCompletedTransfers)
}

// bisyncOptions 组装单轮 bisync 的参数（纯函数，便于回归测试）
func (site *Site) bisyncOptions(filtersFile string) *bisync.Options {
	opt := &bisync.Options{
		Resync:             site.Pull.Resync,
		ConflictResolve:    bisync.PreferNewer,
		ConflictLoser:      bisync.ConflictLoserNumber,
		Workdir:            site.Pull.Workdir,
		FiltersFile:        filtersFile,
		CreateEmptySrcDirs: true,
		Resilient:          true, // 单文件失败不中止整轮
		// CheckSyncFalse：rclone 默认收尾逐文件比对 Path1/Path2 listing 的
		// modtime+size，但 use_server_mod_time 激进档下两端 modtime 语义不同
		// （本地=真实 mtime，OSS=listing LastModified=上传时刻），本服务上传的
		// 对象恒不相等 → resync/常态轮收尾必 abort（2026-12-12 基线轮实测）。
		// 漂移安全由 max_delete_pct 护栏 + .conflictN 副本 + MaxLock 承担。
		// shortcut: 保守档(use_server_mod_time=false)下两端语义一致，可改回
		// CheckSyncTrue 恢复收尾校验，需重跑 resync 重建基线
		CheckSync: bisync.CheckSyncFalse,
		// rclone 默认 0 = 锁永不过期：进程崩溃/被杀后 workdir 的 .lck 永久有效，
		// 之后每轮（含 resync）都以 "prior lock file found" 失败。2h 远大于单轮超时。
		MaxLock: fs.Duration(2 * time.Hour),
	}
	// ResyncMode 非 PreferNone 会让 bisync 强制 Resync=true（resync.go:22），
	// 即每轮全量 merge、永不传播删除。只有首次初始化（pull.resync）才用 PreferNewer，
	// 常态轮次必须是 PreferNone，删除才会走 listing 对比与 max-delete 护栏（ADR-0003）。
	if site.Pull.Resync {
		opt.ResyncMode = bisync.PreferNewer
	}
	return opt
}

// rcloneSlogHandler 把 rclone 库的 slog 日志桥接到本服务 logrus。
// 不桥接时 bisync 的真实失败原因（"bisync aborted" 的详情 NOTICE/ERROR）
// 无处输出，只能看到笼统的 aborted（2026-12-12 基线轮排查实测）。
type rcloneSlogHandler struct{}

func (rcloneSlogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo
}

func (rcloneSlogHandler) Handle(_ context.Context, r slog.Record) error {
	msg := "rclone: " + r.Message
	// vault 内 node_modules 有数千 symlink，rclone 每条发一个
	// "Can't follow symlink without -L" NOTICE，不压会刷爆服务日志（无害且不可配置关闭）
	if r.Level < slog.LevelWarn && strings.Contains(r.Message, "Can't follow symlink") {
		return nil
	}
	// 只记关键错误：Bisync 返回的 err 是笼统的 "bisync aborted"，真实原因
	// （如基线缺失）只出现在这里，供 runBisync 反查（issue #17）
	roundRcloneMsgs.add(r.Message)
	if r.NumAttrs() > 0 {
		var pairs []string
		r.Attrs(func(a slog.Attr) bool {
			pairs = append(pairs, fmt.Sprintf("%s=%v", a.Key, a.Value))
			return true
		})
		msg += " " + strings.Join(pairs, " ")
	}
	switch {
	case r.Level >= slog.LevelError:
		logger.Errorln(msg)
	case r.Level >= slog.LevelWarn:
		logger.Warningln(msg)
	default:
		logger.Infoln(msg)
	}
	return nil
}

func (rcloneSlogHandler) WithAttrs(_ []slog.Attr) slog.Handler { return rcloneSlogHandler{} }
func (rcloneSlogHandler) WithGroup(_ string) slog.Handler      { return rcloneSlogHandler{} }

var rcloneLoggerBridged sync.Once

// bridgeRcloneLogger 只在首次进入 bisync 路径时执行一次，避免影响非 pull 部署
func bridgeRcloneLogger() {
	rcloneLoggerBridged.Do(func() { fs.SetLogger(rcloneSlogHandler{}) })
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
			// 与手动调和轮共用 guard：手动轮进行中则定时轮让路跳过本槽
			guard := guardFor(&pullGuards, site.Name)
			if !guard.tryAcquire() {
				cancel()
				logger.Warningf("site %s: 手动调和轮进行中，定时轮跳过本槽（slot %s）", site.Name, slot.Format(time.RFC3339))
				continue
			}
			status.Lock()
			status.Running = true
			status.LastRun = started.Format(time.RFC3339)
			status.Unlock()
			err := site.runBisync(ctx)
			cancel()
			guard.release()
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
			// 轮已收尾、状态已落定——这里是唯一的轮间窗口，内存护栏检查
			// 只在此处运行，结构上不可能打断进行中的 bisync 轮
			site.checkMemoryWatchdog()
		}
	}()
}
