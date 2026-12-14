package service

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// MemoryWatchdogConfig 进程级内存护栏（issue #13）：独立于任何具体泄漏根因的
// 防御层——轮末看 live heap，超绝对阈值、或连续 N 轮每轮增长 ≥ min_growth_mb
// （单调增长且增量达噪声上限以上，防 vault 自然增长误触发）→ 记日志带前后
// 数据后自愈退出，交 launchd KeepAlive / k8s restartPolicy 拉起。
// 检查只在 bisync 轮结束后运行（调度器单 goroutine，轮间窗口），绝不打断轮。
type MemoryWatchdogConfig struct {
	// 三态：nil=未配置（默认开启）；显式 false 关闭
	Enabled *bool `yaml:"enabled"`
	// live heap 绝对上限（MB），超过立即触发。默认 1024（16GB 机器安全：
	// 常态轮后 live ~100MB，10 倍余量）
	MaxHeapMB int `yaml:"max_heap_mb"`
	// 连续增长轮数，默认 4（5m 轮 ≈ 20 分钟检出）
	ConsecutiveRounds int `yaml:"consecutive_rounds"`
	// 单轮最小增量（MB），默认 1：低于此不计入增长，
	// vault 自然增长（KB 级/轮）不会累积误判
	MinGrowthMB int `yaml:"min_growth_mb"`
}

func (c *MemoryWatchdogConfig) setDefaults() {
	if c.MaxHeapMB <= 0 {
		c.MaxHeapMB = 1024
	}
	if c.ConsecutiveRounds <= 0 {
		c.ConsecutiveRounds = 4
	}
	if c.MinGrowthMB <= 0 {
		c.MinGrowthMB = 1
	}
}

func (c *MemoryWatchdogConfig) enabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

var (
	watchdogHeapMetric = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "s3sync_watchdog_heap_alloc_bytes",
			Help: "轮末强制 GC 后的 live heap（观察序列，自愈重启的判据来源）",
		},
		[]string{"site"},
	)
	watchdogRestartMetric = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "s3sync_watchdog_restarts_total",
			Help: "内存护栏触发的自愈重启次数（触发即进程退出，重启后计数归零，此值只会在退出前被抓到一次）",
		},
		[]string{"site"},
	)
)

// memoryWatchdog 单站点轮末 heap 观察器（调度 goroutine 串行调用，无需加锁）。
type memoryWatchdog struct {
	cfg     MemoryWatchdogConfig
	samples []float64 // MB，oldest→newest，长度 ≤ ConsecutiveRounds
}

// observe 强制 GC 后取 live heap 记入序列并更新 gauge，返回本值（MB）。
func (w *memoryWatchdog) observe(siteName string) float64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	mb := float64(ms.HeapAlloc) / (1 << 20)
	w.samples = append(w.samples, mb)
	if over := len(w.samples) - w.cfg.ConsecutiveRounds; over > 0 {
		w.samples = w.samples[over:]
	}
	watchdogHeapMetric.WithLabelValues(siteName).Set(float64(ms.HeapAlloc))
	return mb
}

// watchdogTrigger 纯判定（可测）：samples 为最近轮末 heap（MB，oldest→newest）。
// 返回 (是否触发, 原因含前后数据)。
func watchdogTrigger(samples []float64, cfg MemoryWatchdogConfig) (bool, string) {
	if len(samples) == 0 {
		return false, ""
	}
	last := samples[len(samples)-1]
	if last > float64(cfg.MaxHeapMB) {
		return true, fmt.Sprintf("live heap %.1fMB 超绝对阈值 %dMB", last, cfg.MaxHeapMB)
	}
	n := cfg.ConsecutiveRounds
	if len(samples) < n {
		return false, ""
	}
	window := samples[len(samples)-n:]
	for i := 1; i < len(window); i++ {
		if window[i]-window[i-1] < float64(cfg.MinGrowthMB) {
			return false, ""
		}
	}
	return true, fmt.Sprintf("连续 %d 轮单调增长（每轮 ≥%dMB）: %s", n, cfg.MinGrowthMB, formatMB(window))
}

func formatMB(v []float64) string {
	s := ""
	for i, x := range v {
		if i > 0 {
			s += " → "
		}
		s += fmt.Sprintf("%.1f", x)
	}
	return s
}

// checkMemoryWatchdog 轮末调用（bisync 已结束、状态已落定）：
// 观察 → 判定 → 触发则记完整日志并退出交 KeepAlive 拉起。
func (site *Site) checkMemoryWatchdog() {
	if !site.MemoryWatchdog.enabled() {
		return
	}
	if site.watchdog == nil {
		cfg := site.MemoryWatchdog
		cfg.setDefaults()
		site.watchdog = &memoryWatchdog{cfg: cfg}
	}
	w := site.watchdog
	mb := w.observe(site.Name)
	trigger, reason := watchdogTrigger(w.samples, w.cfg)
	if !trigger {
		return
	}
	watchdogRestartMetric.WithLabelValues(site.Name).Inc()
	// 触发日志必须自包含：原因 + 前后 heap 序列 + 版本与轮信息，供事后对账
	logger.Errorf("site %s: 内存护栏触发自愈重启——%s；最近 %d 轮轮末 live heap（强制 GC 后）: %s MB；本值 %.1fMB；进程将在 5s 后退出，由 launchd KeepAlive 拉起（版本 %s，时间 %s）",
		site.Name, reason, len(w.samples), formatMB(w.samples), mb, version, time.Now().Format(time.RFC3339))
	time.Sleep(5 * time.Second)
	os.Exit(1)
}
