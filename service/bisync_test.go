package service

import (
	"testing"
	"time"

	"github.com/rclone/rclone/fs/filter"
)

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
	for _, p := range []string{"foo(bar|baz)", "x{2,3}", "a+b", "^head", "*star"} {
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

func TestRcloneOSSRemote(t *testing.T) {
	site := &Site{
		Bucket:          "obsidian-wjw",
		BucketPath:      "JiaweiWu",
		Endpoint:        "https://oss-cn-guangzhou.aliyuncs.com",
		BucketRegion:    "oss-cn-guangzhou",
		AccessKey:       "LTAI5tExample1234",
		SecretAccessKey: "ExampleSecret30charsXXXXXXXX",
		StorageClass:    "Standard",
	}
	want := ":s3,provider=Alibaba,endpoint=oss-cn-guangzhou.aliyuncs.com,region=oss-cn-guangzhou,access_key_id=LTAI5tExample1234,secret_access_key=ExampleSecret30charsXXXXXXXX,storage_class=Standard:obsidian-wjw/JiaweiWu"
	if got := site.rcloneOSSRemote(); got != want {
		t.Errorf("rcloneOSSRemote() =\n%q\nwant\n%q", got, want)
	}

	bare := &Site{Bucket: "b", Endpoint: "oss-cn-hangzhou.aliyuncs.com", AccessKey: "ak", SecretAccessKey: "sk"}
	if got, want := bare.rcloneOSSRemote(), ":s3,provider=Alibaba,endpoint=oss-cn-hangzhou.aliyuncs.com,access_key_id=ak,secret_access_key=sk:b"; got != want {
		t.Errorf("bare endpoint: got %q, want %q", got, want)
	}
}
