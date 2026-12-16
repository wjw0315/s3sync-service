package service

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/rclone/rclone/cmd/bisync"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/filter"
)

// 回归：rclone 后端靠 init() 向 fs.Registry 自注册，库模式不链入
// backend/local、backend/s3 时 fs.NewFs 运行时报 didn't find backend
// （编译期不可见）。若删除 bisync.go 的空导入，此测试先红。
func TestRcloneBackendRegistration(t *testing.T) {
	have := map[string]bool{}
	for _, r := range fs.Registry {
		have[r.Name] = true
	}
	for _, want := range []string{"s3", "local"} {
		if !have[want] {
			t.Errorf("backend %q NOT registered (have %d backends)", want, len(fs.Registry))
		}
	}
}

func TestRcloneLocalFsNewFs(t *testing.T) {
	ctx, ci := fs.AddConfig(t.Context())
	ci.DryRun = true
	if _, err := fs.NewFs(ctx, t.TempDir()); err != nil {
		t.Errorf("local NewFs: %v", err)
	}
}

// 用 rclone 真实 filter 引擎验证：翻译产物作为排除规则时，
// s3sync 会排除的路径必须同样被排除，正常笔记文件必须保留
func assertRcloneExcludes(t *testing.T, rule string, excluded []string, included []string) {
	t.Helper()
	f, err := filter.NewFilter(nil) // nil → 采用 rclone 全局默认过滤配置
	if err != nil {
		t.Fatalf("NewFilter: %v", err)
	}
	if err := f.AddRule("- " + rule); err != nil {
		t.Fatalf("AddRule(%q): %v", rule, err)
	}
	for _, p := range excluded {
		if ok := f.Include(p, 1, time.Now(), nil); ok {
			t.Errorf("规则 %q 应排除路径 %q, 实际保留", rule, p)
		}
	}
	for _, p := range included {
		if ok := f.Include(p, 1, time.Now(), nil); !ok {
			t.Errorf("规则 %q 不应排除正常文件 %q", rule, p)
		}
	}
}

// 翻译后的规则必须与 s3sync IsExcluded 对同一路径集合达成一致（真实配置模式）
func TestRegexToGlobRule(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string // s3sync Go 正则
		want     string // 期望翻译产物（空 = 拒绝翻译）
		excluded []string
		included []string
	}{
		{"DS_Store 大小写类", ".[Dd][Ss]_[Ss]tore", "*?[Dd][Ss]_[Ss]tore",
			[]string{".DS_Store"}, []string{"notes.md"}},
		{"Thumbs 引号包裹", "[Tt]humbs.db", "*[Tt]humbs?db",
			[]string{"Thumbs.db", "dir/thumbs.db"}, []string{"thumbs.dbx"}},
		{"百度上传锁 转义点+行尾锚", "\\.baiduyun\\.uploading\\.cfg$", "*.baiduyun.uploading.cfg",
			[]string{".baiduyun.uploading.cfg", "vault/.baiduyun.uploading.cfg"}, []string{"a.baiduyun.uploading.cfgx"}},
		{"sock 转义点+行尾锚", "\\.sock$", "*.sock",
			[]string{"x.sock", "a/b/c.sock"}, []string{"x.socket"}},
		{"git 目录 前缀类", "[.]git/", "[.]git/",
			[]string{".git/objects/pack/a.pack"}, []string{"github/readme.md"}},
	}

	for _, tt := range tests {
		got := regexToGlobRule(tt.pattern)
		if got != tt.want {
			t.Errorf("%s: regexToGlobRule(%q) = %q, want %q", tt.name, tt.pattern, got, tt.want)
			continue
		}
		if got != "" {
			assertRcloneExcludes(t, got, tt.excluded, tt.included)
		}
	}
}

// 拒绝翻译：含量词/交替/头锚等 glob 表达不了的构造
func TestRegexToGlobRuleRejectsComplex(t *testing.T) {
	// `colou?r` 等：? 是正则量词，译成 glob 会变成「任意单字符」，必须拒绝
	// `a\`、`[abc`、`[a[b]`、`[^x]`：截断/未闭合/类内取反
	for _, p := range []string{"foo(bar|baz)", "x{2,3}", "a+b", "^head", "*star", "colou?r", `a\`, "[abc", "[a[b]", "[^x]"} {
		if got := regexToGlobRule(p); got != "" {
			t.Errorf("regexToGlobRule(%q) 应拒绝翻译, got %q", p, got)
		}
	}
}

func TestNextSlot(t *testing.T) {
	base := time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)
	tests := []struct {
		now      time.Time
		interval time.Duration
		offset   time.Duration
		wantMins int
	}{
		{base, 30 * time.Minute, 0, 30},
		{base.Add(10 * time.Minute), 30 * time.Minute, 0, 30},
		{base.Add(31 * time.Minute), 30 * time.Minute, 0, 60},
		{base.Add(20 * time.Minute), 30 * time.Minute, 15 * time.Minute, 45},
		{base, 30 * time.Minute, 15 * time.Minute, 15},
	}
	for _, tt := range tests {
		got := nextSlot(tt.now, tt.interval, tt.offset)
		if diff := got.Sub(base); diff != time.Duration(tt.wantMins)*time.Minute {
			t.Errorf("nextSlot(%v, %v, %v) = %v, want +%d 分钟", tt.now, tt.interval, tt.offset, got, tt.wantMins)
		}
	}
}

// 回归：凭证只能走 RCLONE_CONFIG_<NAME>_* 环境变量，绝不能出现在
// 远端地址里——rclone 会把地址写进错误、stderr 日志与 workdir 文件名，
// 而 /info 未鉴权暴露 LastError。
func TestConfigureRcloneRemote(t *testing.T) {
	site := &Site{
		Name:            "pro/mac",
		Bucket:          "obsidian-wjw",
		BucketPath:      "JiaweiWu",
		Endpoint:        "https://oss-cn-guangzhou.aliyuncs.com",
		BucketRegion:    "oss-cn-guangzhou",
		AccessKey:       "LTAI5tExample1234",
		SecretAccessKey: "ExampleSecret30charsXXXXXXXX",
		StorageClass:    "Standard",
	}
	name := site.rcloneRemoteName()
	prefix := "RCLONE_CONFIG_" + strings.ToUpper(name) + "_"
	keys := []string{"TYPE", "PROVIDER", "ENDPOINT", "REGION", "ACCESS_KEY_ID", "SECRET_ACCESS_KEY", "STORAGE_CLASS", "UPLOAD_CUTOFF", "CHUNK_SIZE"}
	t.Cleanup(func() {
		for _, k := range keys {
			_ = os.Unsetenv(prefix + k)
		}
	})

	got := site.configureRcloneRemote()
	want := name + ":obsidian-wjw/JiaweiWu"
	if got != want {
		t.Errorf("远端地址 = %q, want %q", got, want)
	}
	if strings.Contains(got, site.SecretAccessKey) || strings.Contains(got, site.AccessKey) {
		t.Fatal("远端地址泄漏凭证")
	}
	if strings.ContainsAny(name, "/:,= ") {
		t.Errorf("remote 名含非法字符: %q", name)
	}

	for k, w := range map[string]string{
		"TYPE":              "s3",
		"PROVIDER":          "Alibaba",
		"ENDPOINT":          "oss-cn-guangzhou.aliyuncs.com",
		"REGION":            "oss-cn-guangzhou",
		"ACCESS_KEY_ID":     site.AccessKey,
		"SECRET_ACCESS_KEY": site.SecretAccessKey,
		"STORAGE_CLASS":     "Standard",
		// ETag 门对齐（OWN-4）：缺失即 16~200MB 大文件双上传路径 ETag 恒失配
		"UPLOAD_CUTOFF": "16Mi",
		"CHUNK_SIZE":    "5Mi",
	} {
		if v := os.Getenv(prefix + k); v != w {
			t.Errorf("%s = %q, want %q", prefix+k, v, w)
		}
	}

	// 不同站点（即使清洗后同名）必须得到不同的 remote 名，避免凭证互串
	if other := (&Site{Name: "pro:mac"}).rcloneRemoteName(); other == name {
		t.Errorf("不同站点的 remote 名冲突: %q", name)
	}
}

// 回归（OWN-4）：UseListR 必须恒开——march 逐目录 LIST 是账单 60-70 倍的
// 主因（双 Mac ≈283 万 GetBucket/天），缺这行即复发。没有此修复本测试红。
func TestApplyBisyncCtxOverrides(t *testing.T) {
	no := false
	build := func(usmt *bool) *Site {
		return &Site{Pull: PullConfig{DryRun: true, MaxDeletePct: 40, UseServerModTime: usmt}}
	}
	for _, tt := range []struct {
		name string
		site *Site
	}{
		{"默认 UseServerModTime=true（nil 兜底）", build(nil)},
		{"显式保守档", build(&no)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, ci := fs.AddConfig(t.Context())
			applyBisyncCtxOverrides(ci, tt.site)
			if !ci.UseListR {
				t.Error("ci.UseListR = false, want true（关闭即目录级 LIST 风暴，OWN-4）")
			}
			if !ci.DryRun || ci.MaxDelete != 40 {
				t.Errorf("DryRun=%v MaxDelete=%d, want true/40", ci.DryRun, ci.MaxDelete)
			}
			wantUSMT := tt.site.Pull.UseServerModTime == nil || *tt.site.Pull.UseServerModTime
			if ci.UseServerModTime != wantUSMT {
				t.Errorf("UseServerModTime=%v, want %v", ci.UseServerModTime, wantUSMT)
			}
		})
	}
}

func TestWriteFilterFile(t *testing.T) {
	site := &Site{
		Name:       "s",
		Exclusions: []string{`\.sock$`, "foo(bar|baz)", `colou?r`},
		Pull: PullConfig{
			Workdir:     t.TempDir(),
			FilterRules: []string{"- *.tmp\n"},
		},
	}
	p, err := site.writeFilterFile()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// 手工规则在前；可翻译的排除保留；含交替/量词（?）的规则被丢弃
	want := "- *.tmp\n- *.sock\n"
	if string(b) != want {
		t.Errorf("filter 文件 = %q, want %q", b, want)
	}
}

// 包含规则收窄时，bisync 必须同样收窄，否则会把刻意排除在云端的目录上传
func TestWriteFilterFileInclusions(t *testing.T) {
	site := &Site{
		Name:       "s",
		Inclusions: []string{`\.md$`},
		Exclusions: []string{`\.sock$`},
		Pull:       PullConfig{Workdir: t.TempDir()},
	}
	p, err := site.writeFilterFile()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	want := "- *.sock\n+ *.md\n- *\n"
	if string(b) != want {
		t.Errorf("filter 文件 = %q, want %q", b, want)
	}
}

// 回归：ResyncMode 非 PreferNone 会让 rclone 强制每轮 Resync=true，
// 删除传播与 max-delete 护栏全部失效。常态轮必须 PreferNone。
func TestBisyncOptions(t *testing.T) {
	site := &Site{Pull: PullConfig{Workdir: "/w", MaxDeletePct: 37, DryRun: true}}
	o := site.bisyncOptions("/f")
	if o.ResyncMode != bisync.PreferNone {
		t.Errorf("常态轮 ResyncMode = %v, want PreferNone", o.ResyncMode)
	}
	if o.Resync {
		t.Error("常态轮不应 Resync")
	}
	if o.FiltersFile != "/f" || o.Workdir != "/w" {
		t.Errorf("filters/workdir 未透传: %+v", o)
	}
	if o.MaxLock <= 0 {
		t.Error("MaxLock 必须 > 0，否则崩溃后锁永不过期")
	}
	if o.ConflictResolve != bisync.PreferNewer || o.ConflictLoser != bisync.ConflictLoserNumber {
		t.Error("冲突策略漂移")
	}

	site.Pull.Resync = true
	o = site.bisyncOptions("/f")
	if o.ResyncMode != bisync.PreferNewer || !o.Resync {
		t.Errorf("初始化轮应 Resync+PreferNewer, got %+v", o)
	}
}

// 回归（#11/#12）：bisync 每轮给进程级 GlobalStats() 设
// SetMaxCompletedTransfers(-1) 且不复位，march 阶段每个 listing 对象一个
// checking Transfer 全部滞留 startedTransfers（PruneTransfers 在 -1 下直接
// return false），长驻进程 ≈8MB/轮线性泄漏。resetRcloneGlobalStats 必须
// ①置空滞留 Transfer（ResetCounters）②解除 -1 陷阱恢复默认裁剪。
func TestResetRcloneGlobalStats(t *testing.T) {
	gs := accounting.GlobalStats()
	t.Cleanup(resetRcloneGlobalStats)
	ctx := context.Background()

	// startedTransfers 无导出读口，反射读取；rclone 升级改字段名时跳过
	// 而非误报（泄漏路径另有部署期 pprof 20 轮验收兜底，见 #12）。
	startedLen := func() int {
		rv := reflect.ValueOf(gs).Elem().FieldByName("startedTransfers")
		if !rv.IsValid() {
			t.Skip("rclone StatsInfo.startedTransfers 字段不存在，疑似升级改名")
		}
		return reflect.NewAt(rv.Type(), unsafe.Pointer(rv.UnsafeAddr())).Elem().Len()
	}
	addDoneTransfers := func(prefix string) {
		for i := 0; i < accounting.MaxCompletedTransfers+50; i++ {
			tr := gs.NewTransferRemoteSize(fmt.Sprintf("%s/file-%d", prefix, i), 1, nil, nil)
			tr.Done(ctx, nil)
		}
	}

	// 前置（泄漏复现）：-1 下一轮的 Transfer 全量滞留
	gs.SetMaxCompletedTransfers(-1)
	addDoneTransfers("leak")
	if n := startedLen(); n != accounting.MaxCompletedTransfers+50 {
		t.Fatalf("前置不成立：-1 下应 %d 个全量滞留，got %d", accounting.MaxCompletedTransfers+50, n)
	}

	resetRcloneGlobalStats()

	// 复位后同等追加应被裁剪回有界（max + 少量 in-flight 余量），
	// 而非随轮数无界累积。
	addDoneTransfers("post")
	if n := startedLen(); n > accounting.MaxCompletedTransfers+10 {
		t.Fatalf("复位后 startedTransfers 应有界（≤%d），got %d", accounting.MaxCompletedTransfers+10, n)
	}
}
