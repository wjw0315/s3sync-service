package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// watchdogTrigger 纯判定表测：issue #13 验收「重启时机在轮间窗口，
// 不打断进行中的 bisync 轮（测试覆盖判定逻辑）」——判定逻辑在此全覆盖。
func TestWatchdogTrigger(t *testing.T) {
	enabled := true
	cfg := MemoryWatchdogConfig{
		Enabled:           &enabled,
		MaxHeapMB:         1024,
		ConsecutiveRounds: 4,
		MinGrowthMB:       1,
	}

	cases := []struct {
		name    string
		samples []float64
		trigger bool
	}{
		{
			name:    "无样本不触发",
			samples: nil,
			trigger: false,
		},
		{
			name:    "绝对阈值超限立即触发",
			samples: []float64{100, 110, 120, 1300},
			trigger: true,
		},
		{
			name:    "样本不足连续轮数不触发",
			samples: []float64{100, 102, 104},
			trigger: false,
		},
		{
			name:    "连续单调增长达每轮增量下限触发",
			samples: []float64{100, 102.5, 105, 108},
			trigger: true,
		},
		{
			name:    "增量低于噪声下限不触发-vault自然增长KB级",
			samples: []float64{100, 100.2, 100.4, 100.6},
			trigger: false,
		},
		{
			name:    "增长中途持平不触发",
			samples: []float64{100, 102, 102, 104},
			trigger: false,
		},
		{
			name:    "回落发生在窗口内打断单调不触发",
			samples: []float64{100, 110, 120, 90, 95},
			trigger: false,
		},
		{
			name:    "回落发生在窗口外-窗口内仍连续单调应触发",
			samples: []float64{100, 103, 90, 94, 98, 102},
			trigger: true,
		},
		{
			name:    "窗口边缘刚好构成单调-旧样本滑出窗口",
			samples: []float64{50, 100, 102, 104, 106},
			trigger: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := watchdogTrigger(tc.samples, cfg)
			assert.Equal(t, tc.trigger, got)
			if tc.trigger {
				assert.Contains(t, reason, "MB")
			}
		})
	}
}

func TestMemoryWatchdogConfigDefaults(t *testing.T) {
	cfg := MemoryWatchdogConfig{}
	cfg.setDefaults()
	assert.Equal(t, 1024, cfg.MaxHeapMB)
	assert.Equal(t, 4, cfg.ConsecutiveRounds)
	assert.Equal(t, 1, cfg.MinGrowthMB)

	// 显式配置不被默认值覆盖
	cfg = MemoryWatchdogConfig{MaxHeapMB: 512, ConsecutiveRounds: 6, MinGrowthMB: 2}
	cfg.setDefaults()
	assert.Equal(t, 512, cfg.MaxHeapMB)
	assert.Equal(t, 6, cfg.ConsecutiveRounds)
	assert.Equal(t, 2, cfg.MinGrowthMB)
}

// 三态开关：未配置默认开启（防御层默认生效），显式 false 关闭。
func TestMemoryWatchdogEnabledTriState(t *testing.T) {
	var cfg MemoryWatchdogConfig
	assert.True(t, cfg.enabled(), "未配置应默认开启")

	off := false
	cfg.Enabled = &off
	assert.False(t, cfg.enabled())

	on := true
	cfg.Enabled = &on
	assert.True(t, cfg.enabled())
}

// 关闭状态下 checkMemoryWatchdog 必须完全静默（不初始化、不采样、不退出）。
func TestCheckMemoryWatchdogDisabledNoop(t *testing.T) {
	off := false
	site := &Site{Name: "noop-site", MemoryWatchdog: MemoryWatchdogConfig{Enabled: &off}}
	assert.NotPanics(t, func() { site.checkMemoryWatchdog() })
	assert.Nil(t, site.watchdog, "关闭时不应懒初始化观察器")
}

// 开启且历史良性：只采样不退出。覆盖调度器轮间挂点的非触发路径
// （触发路径 os.Exit 不可在测试进程内执行，判定逻辑已由表测覆盖）。
func TestCheckMemoryWatchdogHealthySamplesOnly(t *testing.T) {
	on := true
	site := &Site{
		Name: "healthy-site",
		MemoryWatchdog: MemoryWatchdogConfig{
			Enabled:           &on,
			MaxHeapMB:         4096,
			ConsecutiveRounds: 4,
			MinGrowthMB:       1,
		},
	}
	assert.NotPanics(t, func() { site.checkMemoryWatchdog() })
	assert.NotNil(t, site.watchdog)
	assert.Len(t, site.watchdog.samples, 1)
}

// observe 截断逻辑：样本序列长度不超过 ConsecutiveRounds。
func TestMemoryWatchdogObserveCapsHistory(t *testing.T) {
	on := true
	cfg := MemoryWatchdogConfig{Enabled: &on, MaxHeapMB: 4096, ConsecutiveRounds: 3, MinGrowthMB: 1}
	w := &memoryWatchdog{cfg: cfg}
	for i := 0; i < 6; i++ {
		w.observe("cap-site")
	}
	assert.Len(t, w.samples, 3)
}

// 根级配置默认值齐备（传导在 syncSites/reload 显式赋值，site.setDefaults
// 不动 site 字段——TestSetDefaults 的契约）。
func TestConfigWatchdogDefaults(t *testing.T) {
	cfg := &Config{}
	cfg.setDefaults()
	assert.Equal(t, 1024, cfg.MemoryWatchdog.MaxHeapMB)
	assert.Equal(t, 4, cfg.MemoryWatchdog.ConsecutiveRounds)
	assert.Equal(t, 1, cfg.MemoryWatchdog.MinGrowthMB)
	assert.Nil(t, cfg.MemoryWatchdog.Enabled, "未配置时三态指针为 nil=默认开启")
}
