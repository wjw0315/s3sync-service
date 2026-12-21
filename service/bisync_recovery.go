package service

import (
	"strings"
	"sync"
)

// missingPriorListingsMarker 是 rclone bisync 在「上轮被打断、workdir 里没有
// 可用的 prior listings」时打出的错误原文。返回给调用方的 err 只是笼统的
// "bisync aborted"（issue #17 实测），所以只能从桥接过来的 rclone 日志里认。
const missingPriorListingsMarker = "cannot find prior Path1 or Path2 listings"

// filtersChangedMarker / filtersMd5MissingMarker 是 rclone 判定 filters 文件
// 与基线不一致（含 workdir 丢失 md5 记录）时的原文。与基线缺失同类：rclone
// 只会反复要求 "must run --resync"，--resilient 模式下每轮秒败，永不自愈
// （2026-12-21 实测：config.yml 在基线建成后改动，同步停摆 3 天）。
const (
	filtersChangedMarker    = "filters file has changed (must run --resync)"
	filtersMd5MissingMarker = "filters file md5 hash not found (must run --resync)"
)

// isResyncRequiredMsg 判断一条 rclone 日志是否属于「rclone 明确要求
// --resync 才能恢复」的临界错误——基线缺失与 filters 不一致都算。
// rclone 的消息带 ANSI 颜色码（"\x1b[31mBisync critical error: ..."），
// 所以用子串匹配而不是比较整串。
func isResyncRequiredMsg(msg string) bool {
	return strings.Contains(msg, missingPriorListingsMarker) ||
		strings.Contains(msg, filtersChangedMarker) ||
		strings.Contains(msg, filtersMd5MissingMarker)
}

// rcloneMsgRecorder 收集「本轮」rclone 输出的消息，用于在 Bisync 返回笼统
// 错误后反查真实原因。单站点调度 goroutine 串行跑轮，跨站点也串行调用
// reset/Bisync（同一把锁），因此一条记录器够用。
type rcloneMsgRecorder struct {
	mu                 sync.Mutex
	msgs               []string
	resyncRequiredSeen bool // 本轮是否出现过「rclone 要求 resync」标记，避免反复扫描切片
}

// reset 在新一轮 bisync 开始前清空（含自动兜底前的第二次尝试）。
func (r *rcloneMsgRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = nil
	r.resyncRequiredSeen = false
}

// add 记录一条 rclone 消息（由 slog 桥在 Handle 里调用）。
func (r *rcloneMsgRecorder) add(msg string) {
	if isResyncRequiredMsg(msg) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.resyncRequiredSeen = true
		r.msgs = append(r.msgs, msg)
	}
}

// sawResyncRequired 本轮是否检出 rclone 要求 resync 的临界错误。
func (r *rcloneMsgRecorder) sawResyncRequired() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resyncRequiredSeen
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
// 再失败）、且 rclone 明确报告了需要 resync 的临界错误（基线缺失 / filters
// 不一致），才值得自动重跑一次 resync。
func autoResyncNeeded(runErr, ctxErr error, sawResyncRequired bool) bool {
	return runErr != nil && ctxErr == nil && sawResyncRequired
}
