package service

import (
	"strings"
	"sync"
)

// missingPriorListingsMarker 是 rclone bisync 在「上轮被打断、workdir 里没有
// 可用的 prior listings」时打出的错误原文。返回给调用方的 err 只是笼统的
// "bisync aborted"（issue #17 实测），所以只能从桥接过来的 rclone 日志里认。
const missingPriorListingsMarker = "cannot find prior Path1 or Path2 listings"

// isMissingPriorListings 判断一条 rclone 日志是否说明基线缺失。
// rclone 的消息带 ANSI 颜色码（"\x1b[31mBisync critical error: ..."），
// 所以用子串匹配而不是比较整串。
func isMissingPriorListings(msg string) bool {
	return strings.Contains(msg, missingPriorListingsMarker)
}

// rcloneMsgRecorder 收集「本轮」rclone 输出的消息，用于在 Bisync 返回笼统
// 错误后反查真实原因。单站点调度 goroutine 串行跑轮，跨站点也串行调用
// reset/Bisync（同一把锁），因此一条记录器够用。
type rcloneMsgRecorder struct {
	mu       sync.Mutex
	msgs     []string
	sawPrior bool // 本轮是否出现过「基线缺失」标记，避免反复扫描切片
}

// reset 在新一轮 bisync 开始前清空（含自动兜底前的第二次尝试）。
func (r *rcloneMsgRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = nil
	r.sawPrior = false
}

// add 记录一条 rclone 消息（由 slog 桥在 Handle 里调用）。
func (r *rcloneMsgRecorder) add(msg string) {
	if isMissingPriorListings(msg) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.sawPrior = true
		r.msgs = append(r.msgs, msg)
	}
}

// sawMissingPriorListings 本轮是否检出基线缺失。
func (r *rcloneMsgRecorder) sawMissingPriorListings() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sawPrior
}

// lastSeen 返回最近一条命中的原文（用于日志），无则空串。
func (r *rcloneMsgRecorder) lastSeen() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.msgs) == 0 {
		return ""
	}
	return r.msgs[len(r.msgs)-1]
}

// roundRcloneMsgs 当前轮的 rclone 消息记录器（进程级单例，见 rcloneMsgRecorder 注释）。
var roundRcloneMsgs = &rcloneMsgRecorder{}

// autoResyncNeeded 纯判定（可测）：本轮失败、ctx 尚未耗尽（否则第二轮必然立刻
// 再失败）、且 rclone 明确报告了基线缺失，才值得自动重跑一次 resync。
func autoResyncNeeded(runErr, ctxErr error, sawMissingPrior bool) bool {
	return runErr != nil && ctxErr == nil && sawMissingPrior
}
