# bisync 每轮 abort："run --resync to recover" 但 resync 模式下照样失败

- 日期：2026-12-12
- 症状：开启 pull 后 resync 轮 1~3 分钟即失败，`/info` 的 LastError 只有笼统的 `bisync aborted`，提示 "Must run --resync to recover"，而本轮就是 resync。改排除规则/重启无效。
- 环境：s3sync-service local-b976c3e / rclone v1.76.1 库模式 / OSS 桶 19.7 万对象 / use_server_mod_time 激进档（默认）。

## 排查路径

1. `bisync aborted` 是 rclone bisync 的通用收尾错误，真实原因走 fs 日志。服务是 logrus，rclone v1.76 用**内部 slog logger**（`fs/log.go:17 var logger = slog.Default()`），库模式下没人初始化它，日志无声丢失 → 必须桥接：`fs.SetLogger(slog.Handler)`，把 slog Record 转发 `logger.Errorln/Warningln/Infoln`。
2. 桥接后看到决定性日志：每文件一条 `Modtime not equal in listing. Path1: <本地真实mtime>, Path2: <OSS LastModified>`，最后 `Bisync critical error: path1 and path2 are out of sync, run --resync to recover`。
3. 源码定位：`cmd/bisync/resync.go:161` —— resync 收尾在 `opt.CheckSync == CheckSyncTrue && !DryRun` 时跑 `checkSync`（operations.go:491），逐文件比对两边 listing 的 modtime+size，任一不等即 critical abort。
4. 根因：`use_server_mod_time=true`（激进档）下 Path2 listing 记 OSS 的 **LastModified（PUT 上传时刻）**，而本服务上传的对象带 mtime 元数据（真实修改时刻），下载落盘的本地 mtime = 元数据值 ≠ LastModified → checkSync **恒不等**，与 resync/常态轮无关。报错文案 "run --resync" 完全误导。

## 修复

`service/bisync.go` bisyncOptions 加 `CheckSync: bisync.CheckSyncFalse`（跳过收尾 listing 逐文件比对）。漂移安全由既有护栏承担：max_delete_pct（50%）+ `.conflictN` 副本（ADR-0004）+ MaxLock 2h。

保守档（use_server_mod_time=false，HEAD 拿元数据 mtime）下两端语义一致、checkSync 可通过；若某站点退保守档，可改回 CheckSyncTrue 恢复校验，但档位切换后须 resync 重建基线。

## 附带改动（同日）

- rclone slog→logrus 桥接（`fs.SetLogger`，首次进 bisync 路径时 once 注册），此后 bisync 失败原因均可在 service.log 的 `rclone:` 前缀行查到。
- 桥接 handler 过滤 info 级 `Can't follow symlink without -L` NOTICE：vault 内 node_modules 有数千 symlink，每轮刷数千行垃圾日志，rclone 无关闭开关。

## 验证

- 11:00 轮（未修）：`bisync aborted`，1m28s。
- 11:30 轮（CheckSyncFalse）：无错误，1m21s，正式 `.lst` 基线落地（path1/path2 各 139,576 条完全一致），OSS 独有 28,612 文件（Mac/.mimosa/AI 等，已排除 .codync-build 5.7 万缓存）拉回本地 vault。
- 12:00 起常态轮（resync=false）观察中。
