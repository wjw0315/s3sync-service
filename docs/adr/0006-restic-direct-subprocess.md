# 0006 - 备份能力直调 restic 子进程，独立仓库桶

实时同步不是备份：删除会传播、坏状态秒级扩散、无历史可回退（issue #9 立项动机）。站点新增第三能力 `backup`：直调 restic CLI 子进程，把 local_path 快照进独立对象存储仓库。与同步通路（rclone 库）物理隔离：独立桶（`repo_bucket`）、独立调度、独立状态。

## 决策

- **直调 restic 子进程**（`exec.CommandContext`，SIGTERM 优雅退出 + 30s 强杀），单进程部署：s3sync-service 是应用不是库，引入 backrest 会把它变成「管理 backrest 的应用」，部署面翻倍。
- 凭据与仓库密码全走子进程环境变量（`RESTIC_REPOSITORY`/`RESTIC_PASSWORD`/`AWS_*`），argv 零密钥——防 `ps` 与错误日志泄漏。备份桶凭据复用站点级 AK/SK（同账号场景；跨账号留 `backupEnv()` 单点扩展）。
- 调度复用 nextSlot 绝对网格 + offset 错峰（与 ADR-0005 同构）；轮预算 `interval-1m`（不足 5m 取 5m）；站点内单 flight（Running 标志跳过）。
- 排除规则复用 `regexToGlobRule`，但**策略反转**：译不动记 warning 继续备份（宁多勿漏），而非 pull 的拒绝翻译（双向删除危险）。备份是单向安全方向。
- 仓库幂等：每轮先 `snapshots --tag` 探测，失败才 `init`——配置回潮/新站点零手工步骤。
- `forget` 按 `--keep-*` 保留策略但不带 `--prune`；`prune`/`check` 独立周期（默认 168h）到期在同一轮串行补跑（避免与 backup 争抢带宽与 CPU）。

## 被否决的选项

- **托管 backrest 子进程**：部署 2 个应用（backrest + 本服务），运维面翻倍；backrest 的 plan/schedule 概念被本服务调度器直接吸收，剩值为 GUI。
- **backrest 嵌库**：backrest 是应用不是库，强行引入等于把「配置 UI + 调度」全搬进来，与本服务站点模型冲突。
- **restic 嵌库（restic 库包）**：引入 restic 全量 Go 依赖树与仓库格式耦合，升级受制于库版本；CLI 子进程契约稳定且天然隔离崩溃。

## 后果

- 依赖外部 `restic` 二进制（PATH 或 `restic_path`）；启动时 LookPath 校验，失败启动即报、只禁用该站点备份不杀服务。
- prune/check 到期计时在内存，重启后重新计时（代价一轮延迟）。
- 快照密码丢失 = 仓库数据不可恢复，恢复 SOP 必须随文档交付（docs/backup-restore-sop.md）。
- 备份桶流量独立计费（restic 压缩分块 + 增量），与同步桶账单分开核算。

## 实现记录（2026-12-14）

- 切片③③④已落地：`backup.go`（构造/调度/执行）、`/info` BACKUP 块、`errorsMetric` scope=backup、`s3sync_backup_last_success_timestamp` gauge。
- 快照 ID 解析：`restic backup --json` 的 JSONL 末行 `message_type=summary` 带 `snapshot_id`。
- reload 捕获 `*Site` 指针与 pull 同病：backup 配置改动需重启服务（`backupSchedulers` sync.Map 永驻）。
