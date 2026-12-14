# CONTEXT

本仓库（s3sync-service）当前服务的数据同步域的通用语言。只收术语，不收实现细节。

## 术语

- **站点（Site）**：一对「本地目录 ↔ OSS bucket/前缀」的映射，是 s3sync 配置的最小单元。当前唯一站点：JiaweiWu vault。
- **Vault（JiaweiWu vault）**：被同步的 Obsidian 仓库，本体位于 Pro 机的 `baidu_backup/macm1air/own/JiaweiWu`（沿用旧机路径名）。
- **正向通路（push path）**：本地 → OSS 的实时增量上传，由 s3sync-service 承担。语义：事件触发、无条件上传。
- **反向通路（reverse path）**：OSS → 本地的调和通路，本设计的交付目标（拟由 rclone bisync 承担）。
- **写入方（writer）**：能改动 OSS 对象集合的实体。当前共四个：Pro 机 s3sync、Air 机 s3sync、手机 Remotely Save（直写桶）、莫斯科 owncloud 服务器 s3sync（自建 obsidian-pull.py 承担其下行）。
- **设备间同步层**：与 OSS 备份链路并行的另一套通道（fast-note-sync 自建服务器 / easy-sync OneDrive），不属于本域设计范围，但其写入会流入本地 vault。

- **冲突副本（conflict copy）**：冲突裁决的输家文件，重命名带后缀保留在 vault 中，供人工合并。是单人设备切换场景下"自动裁决 + 人做最终合并"的载体。
- **收敛（converge）**：三端（Pro、Air、手机）与 OSS 对同一文件集合达到一致状态的过程。正向通路负责内容实时上传，反向通路负责对账、删除传播与收敛。

- **备份能力（backup）**：站点可选的第三能力（`sync_mode: none|push|bisync` + `backup.enabled` 可叠加，也可 none+纯备份）。直调 restic 子进程把 local_path 快照进独立仓库（ADR-0006），与同步通路物理隔离。
- **备份仓库（restic repo）**：独立对象存储桶（`repo_bucket`/`repo_prefix`）上的 restic 加密仓库。凭据与密码只走子进程环境变量，永不进 argv。
- **快照（snapshot）**：一次备份轮的产物，带 `--tag <site名>`；`last_snapshot_id` 是恢复入口。
- **备份轮（backup cycle）**：仓库幂等探测（snapshots→init）→ backup → forget（retention 全零跳过）；prune/check 到期在同一轮串行补跑。轮预算 `interval-1m`，与调和轮同构。
- **保留策略（retention）**：`--keep-daily/weekly/monthly` 传给 forget；forget 不带 `--prune`，prune 独立周期（默认 168h）。

## 写入方与通路关系（拓扑）

```
Pro vault ──s3sync(推)──▶ OSS ◀──s3sync(推)── Air vault
      ▲                    │ ▲                      ▲
      └──bisync(调和,每30min)┘ └──Remotely Save(直写)──┘ 手机
手机 ──设备间同步层──▶ Pro/Air vault（间接再进 OSS）
莫斯科服务器 ──s3sync(推) + obsidian-pull.py(拉,自建)──▶ OSS
```

- **职责分工**：s3sync 是实时内容推手（永不删除远端）；反向通路是删除传播与对账引擎（Mac 用 bisync，服务器沿用自建 obsidian-pull.py）。
- **成本约束**：莫斯科↔广州 OSS 走公网流出计费（费用爆涨事故根因环境），任何落在服务器上的调和轮次都受此约束；镜像迁移广州 ECS 或限速是独立待决项，不阻塞 Mac 侧设计。
