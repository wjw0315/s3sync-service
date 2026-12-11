# 0002 - uploadFile 加 ETag 门与 mtime 元数据，消除 s3sync×bisync 震荡

s3sync 的 watcher 事件路径是无条件 PUT（`service/s3.go` uploadFile），而 rclone bisync 默认按 size+modtime 比对。两者叠加会永久乒乓：bisync 拉下文件 → s3sync 无条件 PUT 刷新 OSS LastModified → 下轮 bisync 判"远端更新"再拉 → 无限循环。决定在 uploadFile 做两处小改动：① PUT 前 HEAD 比对 ETag（复用 CompareChecksum 的分片 MD5 逻辑），一致则跳过；② 上传时写 `X-Amz-Meta-Mtime` = 文件 mtime，使 rclone 侧远端 modtime 与本地一致。

## 被否决的选项

- **rclone `--size-only`**：手机端同长度文本替换会被漏拉，静默丢失一侧修改——对笔记编辑是常态场景，否决。
- **rclone `--checksum`**：s3sync 分片上传产生复合 MD5 ETag，rclone 无法使用，比对不可靠。

## 后果

- 职责分离定型：s3sync = 实时内容推手；bisync = 删除传播与对账引擎。`retire_deleted` 保持 `false`，删除一律走 bisync。
- 实现期需核验 OSS 对 `X-Amz-Meta-Mtime` 的实际接受形式（可能映射 `X-Oss-Meta-*`）与 rclone Alibaba provider 的元数据键名是否对上。

## 实现记录（2026-12-11）

- OSS multipart ETag 三补丁（大写 hex 拼接、EqualFold、<16MiB 单 PUT 无后缀、存储类空值跳过）已从服务器部署版移植进仓库，与生产逐字节一致；ETag 门复用的是修复后的 CompareChecksum。
- uploadFile 已落地：HEAD（getObjectMeta 一次取 size+ETag）→ 比对一致跳过 PUT；上传带对象元数据 `mtime`（**swift 定点秒**，如 `1733900000.123`，与 rclone s3 后端 `metaMtime`/`swift.TimeToFloatString` 逐字节对齐）。
- 评审纠错：初版误写 epoch 纳秒。rclone 侧 `FloatStringToTime` 解析纳秒会溢出并静默回退 LastModified，ADR-0002 的防乒乓机制会整体失效。已改为 `swift.TimeToFloatString`，并加往返解析回归测试。
- 评审遗留（未改，已知限制）：ETag 门的 `CompareChecksum` 对「本地文件打不开」也返回空串，理论上会把不可读文件当成已同步跳过；该文件本也无法上传，影响仅限日志静默。ETag 门与实际上传之间存在文件被替换的窄窗口。
