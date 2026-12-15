# 超时轮把 bisync 永久 wedged（2026-12-14）

关联 issue：[#17](https://github.com/wjw0315/s3sync-service/issues/17)
现场：本机 LaunchAgent `com.wjw.s3sync-service`，vault 95k 对象，`pull.interval: 5m`。

## 现象

```
{"level":"error","message":"rclone: Bisync critical error: cannot find prior Path1 or Path2 listings, likely due to critical error on prior run"}
{"level":"error","message":"site JiaweiWu-vault: bisync 本轮失败: bisync aborted"}
```

`/info` 里 `last_duration: 1s`、`last_error: bisync aborted`，每轮复现，`sync` 完全停摆。

## 排查（3 步）

1. **确认不是单次偶发**：`/info` 连续两轮都是 `1s` + 同一 error → 状态被写坏，不是网络抖动。
2. **找回触发轮**：日志回溯 `bisync 本轮完成, 耗时` 序列，发现前一轮 `6m42s` 且带 `bisync aborted` —— 超时轮。
   轮预算在 `service/bisync.go` 的 `startPullScheduler`：`timeout := interval - time.Minute`，`< 5m` 时抬到 5m。
3. **确认无自愈路径**：`runBisync` 只把 `site.Pull.Resync` 透传给 rclone，没有「prior listings 缺失 → 自动 resync」的兜底，所以 wedged 是永久的。

## 恢复手法（可复用）

`pull.resync: true` 需要重启才生效（`/reload` 不改 pull 设置），且 resync 全量基线容易再次撞 5m 预算，所以要同时放宽 interval：

1. `~/.config/s3sync-service/config.yml` 改 `resync: true`、`interval: 30m`
2. `launchctl kickstart -k gui/501/com.wjw.s3sync-service`
3. 等一轮成功（本机 95k 对象 55s，`last_error` 空）
4. 改回 `resync: false`、`interval: 5m`，再 kickstart

## 教训

- **打断即写坏状态**：任何「超时/取消」都可能让 workdir 停在半截；库模式包 rclone 时要显式设计「状态不落盘」或「下轮自愈」，不能假设一轮失败是幂等的。
- **轮预算要按真实工作量定**：95k 对象 + 变化的 vault 上 5m 预算偏紧（常态 15–21s，但一次基线校正就能到 6m+）。超时后的代价不是丢一轮，是整个同步停摆。
- **错误信息要可操作**：rclone 原文 `cannot find prior Path1 or Path2 listings` 不会让人想到「去开 resync」，服务层应转换成人话 + 建议动作。

## 修复（issue #17 / PR #19）

`runBisync` 在常态轮失败后做一次判定：本轮失败、ctx 尚未耗尽、且 rclone 桥接日志里出现过
`cannot find prior Path1 or Path2 listings` → 就地重跑一次 `Resync=true` 的基线重建。

为什么要读日志而不是看 err：`bisync.Bisync` 返回的 err 只有笼统的 `bisync aborted`，
真实原因只走 slog。所以 `rcloneSlogHandler.Handle` 把每条消息喂给进程级记录器
`roundRcloneMsgs`（每轮 reset），失败后再反查。

两个配套细节：

- ctx 已耗尽则不重跑（必然立刻再失败），改用 `本轮被超时/取消打断…下一轮若检出基线缺失将自动 resync`
  作为 `last_error`，告诉人下一步会发生什么。
- 兜底只做一次，不再嵌套；resync 也失败才把错误抛给调度器。

验收：`TestIsMissingPriorListings`（rclone 原文含 ANSI 码）、`TestAutoResyncNeeded`（三条件判定表）、
`TestBisyncAutoResyncFallbackE2E`（真实 rclone：建基线 → 删 listings → 常态轮失败并认出原因 →
兜底轮成功 → 常态轮恢复）。E2E 同时锁住 rclone 错误原文，升级 rclone 改措辞会红。
