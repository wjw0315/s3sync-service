package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rclone/rclone/cmd/bisync"
	"github.com/rclone/rclone/fs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBisyncAutoResyncFallbackE2E 用真实 rclone bisync 复现 issue #17 的故障链：
//  1. resync 建基线 → 常态轮成功
//  2. 删掉 workdir 里的 prior listings（等价于上轮被打断写坏基线）
//  3. 常态轮失败，err 本身只有 "bisync aborted"，必须靠桥接日志认出基线缺失
//  4. 兜底轮（Resync=true）成功，同步恢复
//
// 这条测试同时锁住 rclone 的错误原文——升级 rclone 改了措辞会红。
func TestBisyncAutoResyncFallbackE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("真实 bisync 集成测试，-short 下跳过")
	}
	bridgeRcloneLogger()
	// 真实 bisync 会把 checking/copy Transfer 记进进程级 GlobalStats，且
	// fastCopy 会设 SetMaxCompletedTransfers(-1)；清理掉，免得污染同包其他用例
	// （TestResetRcloneGlobalStats 断言全局 startedTransfers 的精确条数）。
	t.Cleanup(resetRcloneGlobalStats)

	base := t.TempDir()
	path1 := filepath.Join(base, "vault")
	path2 := filepath.Join(base, "remote")
	workdir := filepath.Join(base, "work")
	for _, d := range []string{path1, path2, workdir} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(path1, "note.md"), []byte("hello"), 0o644))

	initCtx := context.Background()
	fs1, err := fs.NewFs(initCtx, path1)
	require.NoError(t, err)
	fs2, err := fs.NewFs(initCtx, path2)
	require.NoError(t, err)

	site := &Site{Name: "e2e", Pull: PullConfig{Workdir: workdir, Interval: 5 * time.Minute, Resync: true}}
	run := func(opt *bisync.Options) error {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		roundRcloneMsgs.reset()
		return bisync.Bisync(ctx, fs1, fs2, opt)
	}

	// 1. 建基线
	require.NoError(t, run(site.bisyncOptions("")))

	// 2. 常态轮（基线完好）应成功
	site.Pull.Resync = false
	require.NoError(t, run(site.bisyncOptions("")))
	assert.False(t, roundRcloneMsgs.sawMissingPriorListings())

	// 3. 删掉 prior listings，模拟被打断的轮次
	lsts, err := filepath.Glob(filepath.Join(workdir, "*.lst"))
	require.NoError(t, err)
	require.NotEmpty(t, lsts, "workdir 里应有 bisync 生成的 listings")
	for _, f := range lsts {
		require.NoError(t, os.Remove(f))
	}

	runErr := run(site.bisyncOptions(""))
	require.Error(t, runErr, "基线缺失时常态轮必须失败")
	assert.True(t, roundRcloneMsgs.sawMissingPriorListings(),
		"err 原文是笼统的 aborted，必须能从桥接日志认出基线缺失，实际 err=%v", runErr)
	assert.True(t, autoResyncNeeded(runErr, nil, roundRcloneMsgs.sawMissingPriorListings()))

	// 4. 兜底轮：Resync=true 重建基线
	retryOpt := site.bisyncOptions("")
	retryOpt.Resync = true
	require.NoError(t, run(retryOpt))

	// 5. 基线恢复后常态轮又能跑通
	require.NoError(t, run(site.bisyncOptions("")))
}
