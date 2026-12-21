package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// rclone 原文带 ANSI 颜色码（实测 "\x1b[31mBisync critical error: cannot find
// prior Path1 or Path2 listings, likely due to critical error on prior run"）。
func TestIsResyncRequiredMsg(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		{"带颜色码的真实原文", "\x1b[31mBisync critical error: cannot find prior Path1 or Path2 listings, likely due to critical error on prior run \n\x1b[35mTip: here are the filenames used during this run", true},
		{"无颜色码", "Bisync critical error: cannot find prior Path1 or Path2 listings", true},
		{"filters 与基线不一致", "\x1b[31mBisync critical error: filters file has changed (must run --resync): /x/filter.txt\x1b[0m", true},
		{"filters md5 记录丢失", "Bisync critical error: filters file md5 hash not found (must run --resync): /x/filter.txt", true},
		{"笼统 aborted 不足以判定", "bisync aborted", false},
		{"别的 critical error", "Bisync critical error: cannot find prior lock file", false},
		{"空串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isResyncRequiredMsg(tc.msg))
		})
	}
}

func TestRcloneMsgRecorder(t *testing.T) {
	var r rcloneMsgRecorder

	// 无关消息不置位
	r.reset()
	r.add("Can't follow symlink without -L")
	r.add("bisync aborted")
	assert.False(t, r.sawResyncRequired())
	assert.Empty(t, r.lastSeen())

	// 命中即置位，留原文供日志
	r.add("Bisync critical error: cannot find prior Path1 or Path2 listings")
	assert.True(t, r.sawResyncRequired())
	assert.Contains(t, r.lastSeen(), "cannot find prior Path1 or Path2 listings")

	// filters 变化同样命中（2026-12-21 实测停摆 3 天的触发文案）
	r.reset()
	r.add("\x1b[31mBisync critical error: filters file has changed (must run --resync): /x/filter.txt\x1b[0m")
	assert.True(t, r.sawResyncRequired())

	// 新一轮 reset 后清空，不会跨轮误判
	r.reset()
	assert.False(t, r.sawResyncRequired())
	assert.Empty(t, r.lastSeen())
}

// 判定表：只有在「本轮失败 + ctx 未耗尽 + 检出需 resync 的临界错误」三条件
// 同时成立时才自动重跑 resync，避免超时轮白白再撞一次预算、也避免对普通
// 错误盲目 resync。
func TestAutoResyncNeeded(t *testing.T) {
	errRun := errors.New("bisync aborted")
	cases := []struct {
		name              string
		runErr            error
		ctxErr            error
		sawResyncRequired bool
		wantRetry         bool
	}{
		{"基线缺失且ctx尚在 → 自动兜底", errRun, nil, true, true},
		{"ctx已耗尽 → 不重跑（必然立刻再失败）", errRun, context.DeadlineExceeded, true, false},
		{"未检出需resync错误 → 不盲目 resync", errRun, nil, false, false},
		{"本轮成功 → 不需要", nil, nil, true, false},
		{"全空", nil, nil, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantRetry, autoResyncNeeded(tc.runErr, tc.ctxErr, tc.sawResyncRequired))
		})
	}
}

// 兜底轮必须把 Resync 打开，否则重跑同一份 opt 只会一秒再失败一次。
func TestAutoResyncRetryOptionsEnableResync(t *testing.T) {
	site := &Site{Name: "s", Pull: PullConfig{Interval: 5 * 60 * 1e9}}
	opt := site.bisyncOptions("/tmp/filters.txt")
	assert.False(t, opt.Resync)

	retry := site.bisyncOptions("/tmp/filters.txt")
	retry.Resync = true
	assert.True(t, retry.Resync)
	// 常态轮选项不受影响（每次 bisyncOptions 都从 site 重新组装）
	assert.False(t, site.bisyncOptions("/tmp/filters.txt").Resync)
}
