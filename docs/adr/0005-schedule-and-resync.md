# 0005 - bisync 每 30 分钟错峰调度，merge 语义初始化

vault 4.6GB / 114,517 文件，每轮 bisync ≈ 115+ 次列桶请求 + 本地全量走树（估 2~5 分钟）。两台 Mac 内嵌同一个服务进程跑调度：Pro 在每小时的 :00/:30，Air 在 :15/:45，错峰半个间隔防两机并发调和同一桶。冲突窗口 = 间隔 30 分钟。首次初始化必须走 union/merge 语义的 resync（新版本 `--resync-mode merge`，实现期核验确切行为）：当前 OSS 是两台 Mac 推送的并集，若用旧式 Path1 单向覆盖语义会把另一台独有的文件从 OSS 删掉。初始化流程定为：开桶版本控制 → dry-run 差异报告人工过目 → `--resync` merge → 观察 24h 打点。

## 被否决的选项

- **15 分钟**：请求量翻倍，114K 对象桶上噪音不成比例。
- **1 小时**：冲突窗口翻倍，手机离线编辑场景撞冲突概率上升。

## 后果

- 两机调度错峰只是时间互斥，bisync 无跨机锁；若单轮跑超 15 分钟（桶继续膨胀）需重估间隔。
- bisync 工作目录（快照/锁）放 `~/.local/state/s3sync-service/bisync/<site>/`，绝不放 vault 内，否则会被 s3sync 当数据推上 OSS。

## 实现记录（2026-12-11）

- rclone v1.76.1 **没有** `--resync-mode merge`；但 resync 对「单侧独有文件」本就双向补齐（源码注释：copy any unique files to the opposite path），`--resync-mode` 只裁决两侧都有但不同的版本。初始化取 `ResyncMode=PreferNewer` 即达成 merge 语义。
- 错峰调度已实现：interval 绝对网格 + offset（Pro 0 / Air 15m），reload 不重启调度器（改 interval/offset 需重启服务）。
- MaxDelete/DryRun 必须经 fs ctx 配置注入（bisync.applyContext 从 ctx 读取覆盖 opt 字段），不能只设 Options 字段。
