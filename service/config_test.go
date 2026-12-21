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
	"reflect"
	"testing"
	"time"
)

type SetDefaultsTest struct {
	cfgData  string
	expected bool
}

func TestGetConfig(t *testing.T) {
	configpath = "../test_data/valid_config.yml"
	empty, _ := getConfig()

	if empty {
		t.Error("Expected to get config data, got empty struct")
	}
}

func TestReadConfigFile(t *testing.T) {
	config := readConfigFile("../test_data/valid_config.yml")
	if config == nil {
		t.Error("Expected successful config read for ../test_data/valid_config.yml")
	}
}

func TestReadNonexistentConfigFile(t *testing.T) {
	oldOsExit := osExit
	defer func() { osExit = oldOsExit }()

	var got int
	myExit := func(code int) {
		got = code
	}

	osExit = myExit

	readConfigFile("../test_data/nonexistent_config.yml")

	if exp := 2; got != exp {
		t.Errorf("Expected exit code: %d, got: %d", exp, got)
	}
}

func TestSetDefaults(t *testing.T) {
	SetDefaultsData := []SetDefaultsTest{
		// Valid set with all fields set - no overrides with defaults
		{
			`
aws_region: us-east-1
loglevel: error
upload_workers: 1
checksum_workers: 2
watch_interval: 60000ms
s3_ops_retries: 3
sites:
- name: test-s3sync-service
  local_path: /some/local/path
  bucket: test-s3sync-service
  bucket_path: some_path
  bucket_region: eu-central-1
  storage_class: STANDARD_IA
  access_key: AKIAI44QH8DHBEXAMPLE
  secret_access_key: je7MtGbClwBF/2Zp9Utk/h3yCo8nvbEXAMPLEKEY
  watch_interval: 5m
  s3_ops_retries: 5
  inclusions:
  - test
  sync_mode: bisync
  pull:
    enabled: true
    interval: 30m
    offset: 15m
    max_delete_pct: 50
    workdir: /tmp/bisync-test
    use_server_mod_time: true
`,
			true,
		},
		// Valid set with not all fields set — already normalized in place by
		// readConfigString, so a second setDefaults pass must be a no-op
		{
			`
aws_region: us-east-1
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
`,
			true,
		},
	}

	for _, testSet := range SetDefaultsData {
		config := readConfigString(testSet.cfgData)
		// readConfigString 已对 config.Sites 原位归一（OWN-5 回归修正），
		// 再跑 setDefaults 必须幂等无变化
		for _, site := range config.Sites {
			siteOrig := site
			site.setDefaults(config)
			result := reflect.DeepEqual(site, siteOrig)
			if result != testSet.expected {
				t.Error(
					"For cfgData", testSet.cfgData,
					"expected", testSet.expected,
					"got", result,
				)
			}
		}
	}

	// 第二用例（极简配置）加载后即完成默认值填充
	minimal := readConfigString(SetDefaultsData[1].cfgData)
	site := &minimal.Sites[0]
	if site.SyncMode != "push" {
		t.Errorf("极简站点加载后 SyncMode 应推导为 push，得到 %q", site.SyncMode)
	}
	if site.StorageClass != "STANDARD" {
		t.Errorf("极简站点加载后 StorageClass 应为默认 STANDARD，得到 %q", site.StorageClass)
	}
	if site.Pull.Interval <= 0 {
		t.Errorf("极简站点加载后 Pull.Interval 应有默认值，得到 %v", site.Pull.Interval)
	}
}

func TestConfigDeepCopy(t *testing.T) {
	configpath = "../test_data/valid_config.yml"
	empty, config := getConfig()
	oldConfig := config.DeepCopy()

	if !reflect.DeepEqual(config, oldConfig) {
		t.Error("Expected the deep copy would produce equal configs")
	}

	if empty {
		t.Error("Expected to get config data, got empty struct")
	}
}

// pull.use_server_mod_time 三态归一回归（spec: docs/specs/2026-12-12-pull-use-server-mod-time.md）：
// 未配置默认激进档；显式取值原样保留。显式 false 被归一覆盖 = 已部署机器的
// 成本模式被静默翻转（每对象 HEAD ~16 万次/轮 vs LIST ~163 次/轮，~100 倍差）。
func TestSetDefaultsUseServerModTime(t *testing.T) {
	tests := []struct {
		name    string
		cfgData string
		want    bool
	}{
		{"未配置 默认激进档", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
`, true},
		{"显式 true 保留", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  pull:
    use_server_mod_time: true
`, true},
		{"显式 false 保留", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  pull:
    use_server_mod_time: false
`, false},
	}
	for _, tt := range tests {
		config := readConfigString(tt.cfgData)
		site := &config.Sites[0]
		site.setDefaults(config)
		got := site.Pull.UseServerModTime
		if got == nil || *got != tt.want {
			t.Errorf("%s: UseServerModTime = %v, want 指向 %v", tt.name, got, tt.want)
		}
	}
}

// sync_mode 推导矩阵回归（PRD: GitHub issue #9 评论）：
// 老配置零迁移（无字段按 pull.enabled 推导）；显式 sync_mode 优先并归一 Pull.Enabled。
func TestSetDefaultsSyncMode(t *testing.T) {
	tests := []struct {
		name     string
		cfgData  string
		wantMode string
		wantPull bool
	}{
		{"未配置且无 pull → push", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
`, "push", false},
		{"未配置且 pull.enabled=true → bisync", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  pull:
    enabled: true
`, "bisync", true},
		{"显式 bisync 且 pull.enabled=false → 归一开启 pull", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: bisync
`, "bisync", true},
		{"显式 push 且 pull.enabled=true → 归一关闭 pull", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: push
  pull:
    enabled: true
`, "push", false},
		{"显式 none → 关闭 pull", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: none
  pull:
    enabled: true
`, "none", false},
	}
	for _, tt := range tests {
		config := readConfigString(tt.cfgData)
		site := &config.Sites[0]
		site.setDefaults(config)
		if site.SyncMode != tt.wantMode {
			t.Errorf("%s: SyncMode = %q, want %q", tt.name, site.SyncMode, tt.wantMode)
		}
		if site.Pull.Enabled != tt.wantPull {
			t.Errorf("%s: Pull.Enabled = %v, want %v", tt.name, site.Pull.Enabled, tt.wantPull)
		}
	}
}

// 非法 sync_mode 必须 fail fast（exit 2），不能静默按 push 跑——
// 静默推导会导致配置打错字的站点实际没在双向同步。
func TestSetDefaultsSyncModeInvalid(t *testing.T) {
	oldOsExit := osExit
	defer func() { osExit = oldOsExit }()

	var got int
	osExit = func(code int) { got = code }

	config := readConfigString(`
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: bogus
`)
	config.Sites[0].setDefaults(config)

	if exp := 2; got != exp {
		t.Errorf("Expected exit code: %d, got: %d", exp, got)
	}
}

// 备份块默认值：enabled 才归一；未 enabled 零值原样保留。
func TestSetDefaultsBackup(t *testing.T) {
	enabledCfg := `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  backup:
    enabled: true
    repo_bucket: repo-bucket
    repo_endpoint: https://oss.example.com
    password: pw
`
	config := readConfigString(enabledCfg)
	site := &config.Sites[0]
	site.setDefaults(config)

	if site.Backup.Interval != 24*time.Hour {
		t.Errorf("Interval = %v, want 24h", site.Backup.Interval)
	}
	if site.Backup.PruneInterval != 168*time.Hour {
		t.Errorf("PruneInterval = %v, want 168h", site.Backup.PruneInterval)
	}
	if site.Backup.CheckInterval != 168*time.Hour {
		t.Errorf("CheckInterval = %v, want 168h", site.Backup.CheckInterval)
	}
	if site.Backup.ResticPath != "restic" {
		t.Errorf("ResticPath = %q, want restic", site.Backup.ResticPath)
	}

	disabledCfg := `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
`
	config = readConfigString(disabledCfg)
	site = &config.Sites[0]
	site.setDefaults(config)
	if site.Backup != (BackupConfig{}) {
		t.Errorf("未 enabled 的备份块应为零值，got %+v", site.Backup)
	}
}

// backup.enabled 缺必填项必须 fail fast（exit 2），不等首轮备份才失败（PRD 故事 19）。
func TestSetDefaultsBackupRequiredFields(t *testing.T) {
	cases := map[string]string{
		"repo_bucket": `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  backup:
    enabled: true
    repo_endpoint: https://oss.example.com
    password: pw
`,
		"repo_endpoint": `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  backup:
    enabled: true
    repo_bucket: repo-bucket
    password: pw
`,
		"password": `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  backup:
    enabled: true
    repo_bucket: repo-bucket
    repo_endpoint: https://oss.example.com
`,
	}

	oldOsExit := osExit
	defer func() { osExit = oldOsExit }()

	for missing, cfgData := range cases {
		var got int
		osExit = func(code int) { got = code }
		config := readConfigString(cfgData)
		config.Sites[0].setDefaults(config)
		if exp := 2; got != exp {
			t.Errorf("缺 %s: Expected exit code %d, got %d", missing, exp, got)
		}
	}
}

// DeepCopy 必须带全 sync_mode 与 backup 块，缺字段会让 reload 的
// reflect.DeepEqual 比较误判「配置无变化」。
func TestConfigDeepCopySyncModeBackup(t *testing.T) {
	config := readConfigString(`
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: none
  backup:
    enabled: true
    repo_bucket: repo-bucket
    repo_endpoint: https://oss.example.com
    password: pw
`)
	config.Sites[0].setDefaults(config)
	oldConfig := config.DeepCopy()

	if !reflect.DeepEqual(config, oldConfig) {
		t.Error("Expected the deep copy would produce equal configs")
	}

	config.Sites[0].SyncMode = "push"
	config.Sites[0].Backup.Password = "changed"
	if oldConfig.Sites[0].SyncMode != "none" || oldConfig.Sites[0].Backup.Password != "pw" {
		t.Error("Expected the deep copy would be independent of the original")
	}
}

// 回归（OWN-5 本机部署实测）：站点级归一必须发生在 config 加载时并写回
// config.Sites——此前只在 syncSites goroutine 的局部拷贝上归一，存量配置
// （未显式写 sync_mode）下 /info 的 PUSH 判定与 /api/sites 的 SYNCMODE 落空
func TestReadConfigStringNormalizesSitesInPlace(t *testing.T) {
	cfg := readConfigString(`
sites:
- name: legacy-vault
  local_path: /some/local/path
  bucket: test-s3sync-service
  pull:
    enabled: true
`)
	if len(cfg.Sites) != 1 {
		t.Fatalf("应解析出 1 个站点，得到 %d", len(cfg.Sites))
	}
	site := cfg.Sites[0]
	if site.SyncMode != "bisync" {
		t.Errorf("加载后 SyncMode 应已归一为 bisync，得到 %q", site.SyncMode)
	}
	if !site.Pull.Enabled {
		t.Error("加载后 Pull.Enabled 应保持 true")
	}
	if site.Pull.Interval <= 0 {
		t.Errorf("加载后 Pull.Interval 应有默认值，得到 %v", site.Pull.Interval)
	}
}
