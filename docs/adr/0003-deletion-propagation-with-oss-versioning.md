# 0003 - 删除双向传播，OSS 版本控制兜底

接入 bisync 后 OSS 从"删除也保留的档案库"（`retire_deleted: false`，s3sync 永不删）变为镜像：本地删除经 bisync 传播到 OSS，再传播到另一台 Mac 与手机。误删风险由 **OSS 桶版本控制**兜底（删除变 delete marker，可翻历史版本恢复），并配 `--max-delete` 保守阈值（拟 100，超阈值本轮中止并报警）。版本控制同时是 Phase 2 自动合并的共同祖先来源（见 0004）。

## 被否决的选项

- **无兜底的删除传播**：误删扩散到全部三端且不可恢复。
- **抑制删除**：文件删不掉，反向通路名不副实；且 bisync 无一等公民的禁删开关。

## 后果

- 实现期先核验桶的版本控制状态（当前未开启则先开启，旧版本存储费略增）。
- `retire_deleted` 永久保持 `false`：删除职责全归 bisync，与 0002 的职责分工一致。

## 实现记录（2026-12-11）

- `--max-delete` 在 bisync 里是**百分比**（0~100），不是条数；「拟 100」实为解除护栏。实现取默认 50%，配置项 `pull.max_delete_pct`；>100 会被 rclone 判错并让每轮永久失败，已在 `setDefaults` 钳回 50 并告警。
- 桶版本控制状态仍未核验（实现期待办，开启命令在 OSS 控制台或 PutBucketVersioning）。
- 评审纠错（致命）：初版每轮都传 `ResyncMode=PreferNewer`，rclone 的 `setResyncDefaults` 见 ResyncMode≠PreferNone 就强制 `Resync=true` —— 每轮都是全量 merge，**从不传播删除**，`max_delete_pct` 护栏与本文档的删除传播全部成死代码。已改为：只有 `pull.resync`（首次初始化）才设 PreferNewer，常态轮 PreferNone。
- 评审纠错：watcher 的 RENAME/MOVE 旧 key 删除原先不受 `retire_deleted` 控制。bisync 冲突裁决会把本地输家改名为 `name.conflict1`，watcher 随即删掉 OSS 上刚胜出的 `name`（另一台机器的最新版本）。现已与 REMOVE 一样受 `retire_deleted` 控制（默认 false，删除职责只归 bisync）。
- 已知限制：s3sync 的扫描路径对「本地有、远端无」的文件会无条件重传。若一台机器在 bisync 把删除传播出去之后、下一轮 bisync 之前重启（窗口最长 interval+offset），它会先把文件传回 OSS，删除被复活。缓解只能缩短窗口或改用 snapshot 对账，本轮未做。
