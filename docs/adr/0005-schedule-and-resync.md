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
- 评审补充（运维必须知道）：
  - `MaxLock` 默认 0 = 锁永不过期。进程崩溃/被 kill 后 workdir 的 `.lck` 永久有效，之后每轮（含 resync）都以 "prior lock file found" 失败且无法自愈。已设 2h。
  - 调度器捕获的是整个 `*Site` 指针：`/reload` 之后 pull 配置（凭证、排除规则、interval/offset）全部沿用旧值，改动必须重启服务。正向通路 reload 即生效，两侧行为不同。
  - 单轮超时固定为 `interval-1m`（30m 间隔 → 29m）。bisync 只在成功时落快照，超时被取消会丢弃整轮 listing 扫描；若初始化 resync 轮超预算，快照永远建不起来。首轮若失败，先看 `LastError` 再调整。
  - 每轮对每个远端对象做一次 HEAD 读 mtime（s3 后端 `SlowModTime`，listing 不返回 `X-Amz-Meta-Mtime`）。114K 对象 ≈ 11.4 万次 HEAD/轮，是主要请求成本；必要时调 `--checkers` 或评估 `--use-server-modtime`（会牺牲 mtime 精度，影响 ADR-0004 的 newer 裁决，需先验证）。
  - `filter.txt` 每轮重写；rclone 会比对 resync 时记录的 md5，内容一变就要求重新 `--resync`。改排除规则后需把 `pull.resync` 置 true 跑一轮，再关掉重启。
  - 包含规则（`inclusions`）非默认 `.*` 时已同步进 filter（先排除、再包含、最后 `- *`）；任一包含规则无法翻译则整组退回仅排除模式并告警。
  - 调度 goroutine 跑在 `context.Background()`，站点从配置中移除或 `pull.enabled` 改 false 后不会停止，需重启。workdir 若误配到 vault 内会被正向 watcher 当数据上传，务必保持在 `~/.local/state/`。

## 实现记录（2026-12-12）：UseServerModTime 反转为默认激进档

- 成本实测推翻上文保守倾向：161,747 对象 / 8.21GB 桶、48 轮/天，保守档每对象 1 次 HEAD ≈ 16.2 万次/轮 ≈ 7.8 元/天常态；owner 拍板默认开 `--use-server-modtime`（信 listing 的 LastModified 当 mtime），HEAD 归零，成本降 ~100 倍（~0.1 元/天）。
- 代价即上文所述 mtime 精度损：LastModified 是上传时刻非真实 mtime；对本服务上传的对象（带 mtime 元数据，见 s3.go mtimeMetadata）可能出现「上传时刻 > 本地真实修改时刻」类误判，输家留 .conflictN 副本兜底。审查修正（同日，rclone v1.76.1 源码验证）：无元数据的异构上传（手机/owncloud）在两档下都回落 LastModified——保守档对它们无精度增益；保守档的真实收益 = 本服务上传对象按真实 mtime 裁决。
- 已参数化为 `pull.use_server_mod_time` 三态：未配置默认 true（激进档）/ 显式 true / 显式 false（保守档，多端异构站点用）。改配置重启生效（reload 不重启调度器）；**档位切换使 `.lst` 快照 mtime 语义失配，切换后首轮须 resync 重建基线**。spec 见 `docs/specs/2026-12-12-pull-use-server-mod-time.md`

## 实现记录（2026-12-12）：激进档配套 CheckSyncFalse

- 激进档有原文未覆盖的硬坑：rclone resync/常态轮收尾在 `CheckSyncTrue`（默认）下逐文件比对两边 listing 的 modtime+size，而激进档 Path2 记 LastModified、Path1 记真实 mtime，本服务上传对象（带 mtime 元数据）恒不等 → 每轮 critical abort，报错还误导为 "run --resync to recover"。已在 bisyncOptions 固定 `CheckSync: CheckSyncFalse`；漂移安全由 max_delete_pct + .conflictN + MaxLock 承担。
- 保守档（显式 use_server_mod_time=false）两端语义一致，如需恢复收尾校验可改回 CheckSyncTrue，但须 resync 重建基线（档位切换本就要求重建）。
- rclone 库日志（slog）已桥接进服务 logrus（fs.SetLogger，进 bisync 路径时 once 注册）；此后 bisync 失败原因看 service.log 的 `rclone:` 前缀行。info 级 symlink NOTICE 已在桥接层过滤。
- 排查全程与修复验证见 `docs/bugfix/detail/2026-12-12-bisync-checksync-usmt-abort.md`。
