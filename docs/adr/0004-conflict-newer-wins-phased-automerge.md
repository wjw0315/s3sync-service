# 0004 - 冲突裁决 newer 胜 + 输家留副本；自动合并分阶段

bisync 是文件粒度引擎，无内容级合并。Phase 1：`--conflict-resolve newer`（modtime 新者胜），输家重命名为带后缀副本保留在 vault 中供人工合并，配冲突计数打点。Phase 2 仅当打点显示冲突量真的大时启动：对文本文件做三方合并（`git merge-file`），共同祖先取自 OSS 版本控制的旧版本（以本服务维护的 path→ETag 收敛索引定位），干净则替换、脏则产 `<<<<<<<` 标记；二进制仍走副本路线。

## 参考（EasySync 的同类实现）

vault 内 easy-sync 插件的模型验证了此路线：显式维护 `objects/ancestors-v2` 祖先对象仓 + `sync-auto-merge` 三方合并 + 合不了的进 `pendingConflicts` 队列人工 `KeepLocal/KeepRemote`。它证明"祖先基准 + 三方合并 + 人工兜底"在跨设备 vault 场景成立；差异在于它有 Obsidian 内 UI，本服务是无头服务，人工兜底形态为冲突副本 + 状态面（CLI/日志）。

## 被否决的选项

- **path1（本地）永远胜**：手机端新编辑无理由输给 Mac，无领域依据。
- **冲突不裁决**（bisync 默认 PathError 中止整轮）：一次冲突瘫痪一轮调和，114K 对象规模体验差。
- **输家直接删**：静默丢一侧修改。
- **Phase 1 就做自动合并**：真冲突率未量化前先上合并机制属于过早优化。
