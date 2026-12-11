# Bugfix 索引

修完的问题当场登记在此，新行插在表头下方。同标签同类问题攒够 5 条或每季度，归并到 `lessons-learned.md`。

| 日期 | 症状标签 | 现象（一句话） | 根因（关键词） | 状态 | 最后更新 | 详情 |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-11 | `S3` `OSS` `ETag` `无限重传` | OSS 备份里同一文件每轮扫描都重传，日志刷 `checksums missmatch` | OSS ListObjectsV2 返回**大写** hex ETag，本地算小写 md5，上游 `CompareChecksum` 用裸 `!=` 比较 | 已修复 | 2026-12-11 | [详情](detail/2026-12-11-oss-etag-case-reupload.md) |
| 2026-12-11 | `S3` `OSS` `ETag` `分片` `阈值` | 5～16MB 和 ≥16MB 的文件每轮扫描都判校验不符，无限重传（10 分钟 1.66GB） | 本地按 AWS S3 规则算 ETag：5MB 分片 + md5 原始字节拼接 + `-N`；OSS 实际是 <16MB 单次 PUT（ETag=整文件 md5）、分片用**大写 hex** 拼接 | 已修复 | 2026-12-11 | [详情](detail/2026-12-11-oss-etag-algorithm.md) |
| 2026-12-11 | `watcher` `重复上传` `流量浪费` | 约 20 个 mtime 被反复改写的文件每 1～2 分钟重传一次，10 分钟 1.66GB | watcher 的 `fileWatcher` 入队前不比对远端校验和，只要 mtime 变过就无条件重传 | 已修复 | 2026-12-11 | [详情](detail/2026-12-11-oss-etag-case-reupload.md) |
| 2026-12-11 | `Go构建` `cgo` `pthread.h` | 本机 `go build` 编译本仓库失败：`fatal error: 'pthread.h' file not found` | cgo 默认开启，本机 Xcode/Command Line Tools 头文件缺失（`/usr/local/go` 自带工具链 + 无 CLT 头） | 已修复 | 2026-12-11 | — |

## 状态流转

`待修复 → 修复中 → 待验证 → 已修复`。未复测最多写 `待验证`；闭环必须推到 `已修复`。
