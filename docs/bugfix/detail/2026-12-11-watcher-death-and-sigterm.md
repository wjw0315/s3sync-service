# watcher 遇 ENOENT 静默退出，且 SIGTERM 处理死锁；RENAME 误删远端

- 日期：2026-12-11
- 状态：`待验证`
- 最后更新：2026-12-11
- 影响范围：`service/watcher.go`（正向通路事件循环）、`service/bisync.go`（引入并发写入方后触发）
- 症状标签：`watcher` `rclone` `同步停摆` `误删远端`
- 现象：两个独立故障，都只在反向通路（rclone）跑起来后出现：
  1. 正向实时上传整体停掉，日志无 error，进程还活着。
  2. bisync 冲突裁决把本地输家改名为 `name.conflict1` 后，OSS 上刚胜出的 `name` 被秒删。
- 排查路径：
  1. watcher 的 event goroutine 里，`fileWatcher` 返回 error 时直接 `return`，goroutine 死亡 → 后续事件无人消费，上传队列饿死。rclone 下载是「写 `.partial` → rename 成终名」，watcher 收到事件后再 `os.Stat` 时 `.partial` 已不存在 → 偶发 ENOENT → 死亡。
  2. 死亡后，`siteStopperChan`（无缓冲）在 SIGTERM 处理路径上无人接收 → 主 goroutine 永久阻塞，服务无法优雅退出。
  3. RENAME/MOVE 分支里对旧 key 的删除调用不受 `RetireDeleted` 控制，与 REMOVE 不一致；bisync 改名后 watcher 看到 RENAME，把旧 key 删了。
- 根因：错误处理策略过激（一次性错误 = 永久退出）；无缓冲停止通道依赖消费者存活；RENAME 删除漏加 `retire_deleted` 门。
- 修复：`43c4159`。`service/watcher.go`：
  - `fileWatcher` 出错改为 Debug 日志 + `continue`，不退出；
  - goroutine 改为 `defer wg.Done()`，去掉分支内内联 `Done()`；
  - RENAME/MOVE 旧 key 删除移入 `if site.RetireDeleted { ... }`。
- 验证：`go build`/`go vet`/单测通过；watcher 是事件循环集成路径，无单测覆盖，行为验证需在真实 vault 上「rclone 下载大量文件 + Ctrl-C」复测，故状态 `待验证`。
- 复发记录：—
