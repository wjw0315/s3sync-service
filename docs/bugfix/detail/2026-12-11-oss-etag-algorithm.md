# OSS 的 ETag 计算规则与本地校验和算法对齐（2026-12-11）

## 现象

打完「ETag 大小写」补丁后，大部分文件不再重传，但仍有约 20 个文件（`.git/index`、
`归档.zip`、`herdr-plus`、几个 `恢复套件/*.tar.gz`、`grok-1.0.70`）每 1～2 分钟重传一次，
10 分钟 1.66GB。日志里每条重传前都有一条 `checksums missmatch`，且**本地校验和与远端 ETag
每次都一样**（既不是大小写差异，也不是内容真变了）。

## 根因：本地算的 ETag 规则和 OSS 的上传规则对不上

上游 `service/local.go` 的 `CompareChecksum` 只按一种规则算本地校验和：
按 5MB 切块，逐块 md5，把各块 md5 **原始字节**拼起来再 md5，块数 >1 时加 `-N` 后缀。
这是 **AWS S3** 的 multipart ETag 规则。OSS 实际有两处不同：

1. **小于 16MB 的对象走单次 PUT**，远端 ETag = 整个文件的 md5，**不带 `-N` 后缀**。
   上游按 5MB 分块算，5～16MB 的文件必然算出 `xxx-N`，永远对不上 → 无限重传。
2. **multipart 的分片 md5 用大写 hex 拼接**，不是原始字节：
   `ETag = md5( 大写hex(md5(part1)) + 大写hex(md5(part2)) + ... ) + "-N"`。

阈值来自 AWS SDK v2 `feature/s3/transfermanager`：
`defaultMultipartUploadThreshold = 16MB`（`api_op_UploadObject.go:13`），
小于它走 `singleUpload`（`api_op_UploadObject.go:949`）；
分片大小由 s3sync 自己设成 5MB（`service/s3.go` `o.PartSizeBytes`）。

## 验证方式

写了一个一次性探针（`tmpprobe/main.go`，已删）：用**同一个 transfermanager**把确定性内容
上传到 OSS 临时 key，再 HEAD 拿 ETag，对比几种候选算法：

```
size=8388608  remoteETag="7A3231D5B43EF8020B1F44ED287B79F5"     ← 单次 PUT
  plain-md5     = 7a3231d5b43ef8020b1f44ed287b79f5               ✅ 命中
size=20971520 remoteETag="DF60972345974387689F5CE223049B97-4"   ← 分片
  md5ofmd5s-5MB = 32ef94e5e33b55636378b7b9a9bc1cf2-4             ❌
  md5ofmd5s-eq  = 32ef94e5e33b55636378b7b9a9bc1cf2-4             ❌
  md5(大写hex各片md5) = df60972345974387689f5ce223049b97-4        ✅ 命中
```

再用 vault 里的真实文件复核（29MB 的 `codex-config-portable-20261023-230815.tar.gz`，6 片）：
本地按新规则算 `08df880ca4285e9739d8b1561ccbf2b1-6`，远端 ETag `08DF880CA4285E9739D8B1561CCBF2B1-6` ✅。

## 修法

`service/s3.go` 抽常量，与上传参数共用一份：

```go
const (
	multipartThreshold = 16 * 1024 * 1024   // transfermanager defaultMultipartUploadThreshold
	uploadPartSize     = 5 * 1024 * 1024    // 与 o.PartSizeBytes 一致
	maxUploadParts     = 10000              // transfermanager defaultMaxUploadParts
)
```

`service/local.go` 的 `CompareChecksum` 改成与上传规则对齐：

- `size < 16MB` → 整个文件 md5（小写 hex 比较，大小写不敏感）；
- `size >= 16MB` → 按 5MB 分片，**同时**算 OSS 风格（md5 原始字节拼 md5-of-md5s，给 AWS S3 用）
  和 OSS 风格（大写 hex 拼 md5-of-md5s），远端 ETag **命中任一**即认为一致；
- 分片数超 10000 时按 SDK `initSize()` 的规则放大分片（`size/10000+1`）。

保留 AWS S3 那套算法是为了不破坏 S3 用户；两种都算，多一次 md5 拼接，代价可忽略。

## 验证

- `go test ./service/`：除 `TestPrometheusExporter`（本机 9350 端口被运行中的服务占用，
  环境问题）外全绿。新增 `TestCompareChecksumETagAlgorithm` 覆盖三种情形：
  单次 PUT 的 ETag、OSS 分片 ETag、AWS S3 分片 ETag，以及交叉不匹配。
- 重装重启后（20:30:23），初始同步只报 1 条 mismatch（`.git/index`，本来就在每秒变），
  只上传 1 个文件；约 20 个反复重传的文件**不再重传**。
- 全量对账（`/tmp/verify_etag.py`：LIST 全桶 182,499 个对象，逐个本地文件按 OSS 规则算 ETag
  与远端比对）：

  ```
  本地核对文件数 95673  按大小分档 {'<5M': 95570, '5-16M': 72, '>=16M': 31}
  ETag 不一致 0
  ```

  5～16MB 段 72 个文件、≥16MB 段 31 个文件全部对上。

## 遗留

- `docs/bugfix/README.md` 里 372 个「本地有远端无」的文件是被排除项
  （`.DS_Store`、`.baiduyun.uploading.cfg`、venv 里的软链等），不是漏传。
- 远端对象数 182,499 远大于本地文件数 95,673：桶里还有另一台机器（macm1air）写的对象
  和历史残留，本次不动。
