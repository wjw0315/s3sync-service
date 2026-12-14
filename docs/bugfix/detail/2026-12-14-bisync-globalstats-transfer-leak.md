# bisync 每轮内存泄漏（rclone GlobalStats Transfer 滞留）

- 日期：2026-12-14　状态：待验证　标签：`bisync` `内存泄漏` `rclone` `GlobalStats`
- 关联：issue [#11](https://github.com/wjw0315/s3sync-service/issues/11)（诊断）[#12](https://github.com/wjw0315/s3sync-service/issues/12)（修复）[#13](https://github.com/wjw0315/s3sync-service/issues/13)（护栏）PR #14（pprof 诊断端点）

## 现象

本机（Air）s3sync LaunchAgent 常驻 6.5h 后活动监视器内存 4.71G。
metrics：GC 后 live heap 776MB / 6.8M 对象，且每轮 bisync（5m 一轮）线性 +8MB；
goroutines 41 稳定、GC 中位 2ms——无 goroutine 泄漏、GC 健康，纯 live 数据泄漏。
footprint 实测 1.38GB，4.71G 为活动监视器全口径（live × GOGC headroom + 扫描期毛值 + 压缩/换出页）。

## 排查路径（可复用手法）

1. **ps RSS 只有 4.6MB 是假象**——页被压缩/换出，用 `footprint <pid>` 看真实占用；
   Go 进程 VSZ 巨大（394GB）是 darwin 运行时保留地址空间，正常。
2. **先看自带 metrics**（`go_memstats_heap_alloc/objects`、goroutines、GC 用时）排除 goroutine/GC 问题，锁定 live 数据泄漏。
3. **无 pprof 时先算账**：95 轮 × ~8MB/轮 ≈ 776MB，与实测吻合 → 指向「每轮泄漏一份全量 listing 级数据」，再顺 rclone 源码找全局态。
4. **加 pprof 一锤定音**（PR #14：`-pprof-port 6060` 仅 loopback）。两轮之间 `heap?gc=1`（**必须 gc=1 强制 GC，否则把未回收垃圾当泄漏**：本例非强制 diff 里 ForObject/watcher 的"增长"强 GC 后全部消失）。
5. `go tool pprof -base=A.prof B.prof -top` 看增量，`-peek <func>` 钉分配栈。

## 根因（rclone v1.76.1，库模式）

调用链（pprof 实证，+8MB/轮全部落在此链）：

```
cmd/bisync/march.go:133 ForObject（:174 ForDir 同理，每个被 list 的文件/目录一个）
  → fs/accounting/stats.go:809 StatsInfo.NewCheckingTransfer（noHistory=false）
  → stats.go:911 AddTransfer：append 进 GlobalStats().startedTransfers
```

滞留不清理的三个合力：

1. `cmd/bisync/queue.go` fastCopy 每轮 `accounting.Stats(ctx).SetMaxCompletedTransfers(-1)`
   （注释：graceful shutdown 需完整清单），ctx 无 stats group → 打在**进程级单例 GlobalStats()** 上；
2. 轮结束**不复位**；
3. `stats.go:962 PruneTransfers` 在 `maxCompletedTransfers < 0` 时直接 `return false`
   ——裁剪永久失效；`RemoveDoneTransfers()` 只是 `for PruneTransfers() {}`，同样被 -1 短路。

rclone CLI 一次性进程跑完就退，不暴露；**库模式长驻进程**（本服务 5m 一轮）才踩中。
~30.9k entries/轮 × ~260B（Transfer 结构 + remote 路径串）≈ 8MB/轮。

## 修复

服务侧轮末重置（`service/bisync.go` `runBisync` 内 `defer resetRcloneGlobalStats()`）：

```go
func resetRcloneGlobalStats() {
	gs := accounting.GlobalStats()
	gs.ResetCounters() // 无条件 startedTransfers = nil
	gs.SetMaxCompletedTransfers(accounting.MaxCompletedTransfers) // 恢复默认 100，解除 -1 陷阱
}
```

回归测试 `TestResetRcloneGlobalStats`：反射读 startedTransfers 长度，断言
①-1 下全量滞留（复现）②复位后同等追加被裁回 ≤ max+10（有界）。

## 复现/验收

- 复现：连续两轮 bisync 后 `curl '127.0.0.1:6060/debug/pprof/heap?gc=1'` diff，
  泄漏版 `newTransferRemoteSize`/`path.Join` 每轮 +4~8MB。
- 验收（#12）：≥20 轮后 live heap 稳定在轮后基线 ±10%。
- 采样产物（2026-12-14）：`/tmp/s3sync-prof/`。

## 教训

- 库模式嵌 rclone 这类"CLI 优先"的库：任何**进程级全局态**（stats/filter/cache/config）
  在长驻宿主里都要审一遍生命周期，CLI 的"跑完即弃"假设不成立。
- pprof 看泄漏必须 `?gc=1`，否则把垃圾当泄漏、把噪声当机制（本例曾据此误判 bisyncRun 本体泄漏）。
- 候选上游修复：rclone 在 Bisync 收尾复位该标志——CLI 行为不变，库模式不再泄漏（值得报 upstream）。
