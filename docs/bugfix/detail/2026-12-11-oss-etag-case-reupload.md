# OSS ETag 大小写导致无限重传（2026-12-11）

## 现象

本机把 vault `/Users/jiaweiwu/baidu_backup/macm1air/own/JiaweiWu` 备份到阿里云 OSS 桶 `obsidian-wjw` 时，
日志持续刷：

```
<file>: checksums missmatch, local checksum is d35632b60022d63d8a428042f1f68c1c, remote - D35632B60022D63D8A428042F1F68C1C
successfully uploaded file: obsidian-wjw/AI/AGENTS.md
```

同一个文件每一轮扫描都被判定「不一致」→ 重新上传 → 永远不一致。11 万文件规模下表现为
持续出流量、CPU 打满，远端对象数/大小不再收敛。

## 根因

- OSS `ListObjectsV2` 返回的 ETag 是**大写** hex；AWS S3 是小写。
- 本地 `CompareChecksum` 用 `hex.EncodeToString` 产出**小写** md5。
- 上游 `service/local.go` 用裸 `!=` 比较 → 大小写不同即判定不一致。

AWS S3 上不会暴露，因为两端都是小写。这是 OSS 专有的坑。

## 修法

`service/local.go`：

```go
// OSS returns ETag in upper-case hex, AWS S3 in lower-case; compare case-insensitively
// to avoid an endless re-upload loop (see own-software-setup 16.3 坑 1).
if !strings.EqualFold(sumHex, checksumRemote) {
```

## 验证

2026-12-11 重编译安装（`CGO_ENABLED=0 go build`，本机缺 `pthread.h`）并重启 launchd 后：

- 当日日志里 `checksums missmatch` 共 67 条，逐条比对 local/remote hex：**大小写-only 差异 0 条**，
  剩余 67 条都是真实内容不同（vault 在另一台机器后有更新），上传一次即匹配。
- 当日 `successfully uploaded` 219 条 → **219 个唯一 key，零重复**，说明没有再进重传循环。

## 附带坑：本地编译必须关 cgo

本机 `go build` 直接报：

```
# runtime/cgo
gcc_libinit_unix.c:14:10: fatal error: 'pthread.h' file not found
```

`/usr/local/go` 有工具链但本机没装 Command Line Tools 的 libc 头。用 `CGO_ENABLED=0` 编纯静态即可
（该服务不依赖 cgo）：

```bash
CGO_ENABLED=0 GOPROXY=https://goproxy.cn,direct go build \
  -ldflags "-X github.com/mazay/s3sync-service/service.version=local-$(git rev-parse --short HEAD)" \
  -o ~/.local/bin/s3sync-service .
```

## 多机部署提醒

macm1air / ownMacPro / 其他机器都各自拉一份源码编译，**每台机器打补丁前先 grep 一遍
`multipartThreshold`（`service/local.go` + `service/s3.go`）和 `getObjectETag`**
（`service/s3.go` + `service/watcher.go`），三个补丁都在才算打过。升级上游版本后同样要重打。
本次三个补丁的完整说明见 [2026-12-11-oss-etag-algorithm.md](2026-12-11-oss-etag-algorithm.md)。

---

# 附：watcher 事件导致的无条件重传（同一场景第二个坑）

## 现象

打上 ETag 补丁后，「所有文件反复重传」消失了，但仍有 **约 20 个文件**每隔 1～2 分钟被重新上传一次：

```
19:35:12 herdr-plus: checksums missmatch, local checksum is 4ad32c92..., remote - 3DAFE211...
19:35:46 successfully uploaded file: obsidian-wjw/.../herdr-plus
19:36:41 successfully uploaded file: obsidian-wjw/.../herdr-plus     ← 没有新的 mismatch 记录
19:38:25 successfully uploaded file: obsidian-wjw/.../herdr-plus
```

10 分钟内重复上传 **1.66 GB**（含 179 MB 的 `grok-1.0.70`），按此速率约 200 GB/天。

## 根因

1. 这些文件的**本地 mtime 一直被外部进程改写**（`.git/index` 每分钟变、`tar.gz`/二进制被反复重写），
   FS watcher（radovskyb/watcher，轮询 `watch_interval`）因此不断产生 Write 事件。
2. watcher 的上传路径 `fileWatcher()`（`service/watcher.go`）**只等 mtime 静止 30 秒就直接入上传队列，
   不做任何校验和比对**。初始同步路径（`FilePathWalkDir` → `CompareChecksum`）是比对的，
   但 watcher 这条路没有 → 只要 mtime 变过就重传，哪怕远端内容一模一样。

## 修法

`service/s3.go` 新增远端 ETag 查询：

```go
// getObjectETag returns the ETag of a remote object, or an empty string if it does not exist
func (site *Site) getObjectETag(s3Key string) string {
	if site.client == nil {
		return ""
	}
	obj, err := site.client.HeadObject(context.TODO(), &s3.HeadObjectInput{...})
	if err != nil || obj.ETag == nil {
		return ""
	}
	return strings.Trim(*obj.ETag, "\"")
}
```

`service/watcher.go` 的 `fileWatcher()` 入队前先比对远端校验和，内容一致就跳过：

```go
s3Key := generateS3Key(site.BucketPath, site.LocalPath, filepath)
if len(CompareChecksum(filepath, site.getObjectETag(s3Key), site)) == 0 {
	logger.Debugf("the remote object is up to date, skipping upload: %s", filepath)
	return nil
}
```

`CompareChecksum` 返回空串的两种情况都表示「不用传」：校验和一致，或文件已被删除/读不出来。
`site.client == nil` 的判断是为了让 `TestWatch`（mock site 没有 S3 client）不 panic。

## 验证

- `go test ./service/`：除 `TestPrometheusExporter` 外全绿（该用例失败是因为本机 9350 端口被运行中的
  服务占用，与本次改动无关）。
- `TestCompareChecksum` 新增一条大写 ETag 用例（`18DEB71F...` 期望判定为一致）。
- 重装重启后（见下节）重复上传是否停止：见「部署后实测」。

## 外部改写 mtime 的进程

本次未定位到具体写进程（BaiduNetdisk 在工作时段已被 `baidu-sync-schedule` 停掉；其余 LaunchAgent
都不写这些文件）。补丁的作用是**不管谁在改 mtime，内容没变就不重传**，从源头掐掉流量浪费。

