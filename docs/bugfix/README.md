# s3sync-service 问题记录

本目录是 bug 修复的唯一索引。排查新问题前先搜这里：

```bash
grep -inE '<症状关键词|技术关键词>' docs/bugfix/README.md
grep -rl '<关键词>' docs/bugfix/detail/
```

| 日期 | 症状标签 | 现象（一句话） | 根因（关键词） | 状态 | 最后更新 | 详情 |
|------|---------|--------------|--------------|------|---------|------|
| 2026-12-16 | `OSS` `请求费` `bisync` `LIST风暴` | OSS 日账单比 Obsidian 插件时代高 60-70 倍，双 Mac 每天打 ≈283 万 GetBucket 读请求 | bisync march 逐目录 LIST（delimiter 游走 ≈4900 次/轮），双 Mac 5 分钟一轮 ×24h；UseListR（--fast-list）未开，递归分页本可 96 次/轮 | 待验证（OWN-4：`ci.UseListR=true`，PR 待合并部署） | 2026-12-16 | [detail/…](detail/2026-12-16-oss-bill-list-storm.md) |
| 2026-12-16 | `S3` `OSS` `ETag` `重传循环` | 服务器每个 6h 槽位重复下载同一 190.4MB .git packfile（每槽 ≈0.29GB 纯循环流量），本机 watcher 反复重传 16~200MB 大文件 | rclone s3 默认 UploadCutoff=200Mi 走单次 PUT（ETag 无 -N 后缀），与 watcher CompareChecksum 的 16MB 分片阈值语义不一致 → ETag 门恒失配 → 重传刷新 LastModified → 对端 PreferNewer 重复下载。**ETag 标签第 3 个日期，三振晋升条件达成（2026-12-11×2 + 2026-12-16），待夜间复盘出提案** | 待验证（OWN-4：rclone `upload_cutoff=16Mi`+`chunk_size=5Mi` 对齐，PR 待合并部署） | 2026-12-16 | [detail/…](detail/2026-12-16-oss-bill-list-storm.md) |
| 2026-12-15 | `备份` `恢复` `站点名` `映射资料` | 恢复时快照只带 `--tag <站点名>`，时间久了忘记站点名/原目录就无法反查恢复入口 | 备份桶没有落盘「站点名 ↔ local_path ↔ 仓库地址」映射资料，恢复只能依赖人工记忆配置 | 已修复（备份成功后写 `s3sync-backup-meta/<站点归一>.json`，不含密码/AK/SK；`CGO_ENABLED=0 go test ./service` 90 通过） | 2026-12-15 | — |
| 2026-12-14 | `bisync` `wedged` `ctx超时` `listings` | 一轮 bisync 被 ctx 超时打断后，后续每轮 1s 内 abort（cannot find prior Path1 or Path2 listings），同步永久停摆 | 超时轮未留下完整 prior listings，且服务无自动 resync 兜底；轮预算 = interval−1m（下限 5m）对 95k 对象偏紧（16:42 轮 6m42s 超时） | 待验证（issue #17：检出基线缺失即自动 resync 兜底 + 超时轮 last_error 说人话，PR #19） | 2026-12-14 | [detail/…](detail/2026-12-14-bisync-timeout-wedge.md) |
| 2026-12-14 | `bisync` `内存泄漏` `rclone` `GlobalStats` | 本机 s3sync 常驻进程内存涨到 4.71G（GC 后 live heap 776MB/6.8M 对象，≈8MB/轮线性涨） | rclone bisync march 阶段每个 listing 对象建 checking Transfer 滞留进程级 GlobalStats().startedTransfers；fastCopy 设 SetMaxCompletedTransfers(-1) 使 PruneTransfers 永久失效且轮末不复位（库模式长驻进程才踩中） | 已修复（PR #15 合并 master 994af13；验收：轮末强制 GC 后 live heap 50.0→50.2MB 持平，修复前 ≈8MB/轮） | 2026-12-14 | [detail/…](detail/2026-12-14-bisync-globalstats-transfer-leak.md) |
| 2026-12-14 | `Git` `commit-only` `untracked` | `git commit --only -- <新文件>` 报 `pathspec 'xxx' did not match any file(s) known to git`，新文件进不了精确提交 | `--only` 的 pathspec 只匹配已跟踪文件；untracked 文件须先 `git add` 进 index 才能被 `--only` 引用，add 后重跑即成 | 已修复（ee59602 落地实证） | 2026-12-14 | — |
| 2026-12-14 | `Makefile` `RELEASE_VERSION` `make-test` | 本机跑 `make test` 直接 `Makefile:31: RELEASE_VERSION value is not set` 中止，与测试本身无关 | Makefile 顶层 `ifndef RELEASE_VERSION` 的 `$(error)` 对所有目标生效（含与发布无关的 test），规避=`RELEASE_VERSION=test make test`；另有已记录的 SDKROOT/cgo 坑叠加 | 待修复 | 2026-12-14 | — |
| 2026-12-12 | `bisync` `remotely-save` `回潮` `Obsidian` `PreferNewer` | 止血被撤销**两次**：19:45 服务器残留旧版经 watcher 上传 OSS，Mac 20:00 bisync 轮 PreferNewer 拉回；20:19 重修后 **Obsidian 退出时内存态覆写 community-plugins.json（20:42:58）**又把插件加回去并同步全链路 | ①双端分叉仅单端止血+watcher 无脑上传+mtime 裁决回潮；②改 Obsidian 配置文件时 Obsidian 仍在运行——退出时它会用内存态覆写磁盘配置，止血必须先杀干净 Obsidian 再编辑 | 已修复（12-13 14:00 常态轮收敛，三端 md5 一致验证） | 2026-12-13 | [detail/…](detail/2026-12-12-owncloud-stale-file-regression.md) |
| 2026-12-12 | `bisync` `resync` `goroutine-dump` `轮预算` | owncloud 服务器 20:00/22:00 两轮 resync 的 .lst-new 停在 60 字节 40+ 分钟，疑似 listing 死锁 | SIGQUIT goroutine dump 实证非死锁：resyncDir→march 在 copy 阶段磨 57k 对象 HEAD+GB 级传输（283ms RTT/33% 丢包）+watcher 启动全量 walk 抢 2C2G；.lst-new 收尾才写；2h 轮预算 1h59m 装不下 | 已修复（12h 预算下 08:00 槽位轮 11m36s 建成基线 59,931 条/侧） | 2026-12-13 | [detail/…](detail/2026-12-12-owncloud-resync-budget.md) |
| 2026-12-12 | `测试` `端口冲突` `环境依赖` | 本机 `go test` 必红但没有任何 `--- FAIL` 行（CI 却绿） | 两个测试写死 9350/8090 端口，与本机常驻生产实例（LaunchAgent）抢端口；绑定失败走 `logger.Fatal` 直接杀死测试二进制，故无失败行 | 已修复 | 2026-12-12 | — |
| 2026-12-12 | `OSS` `流量暴增` `Obsidian` `remotely-save` | 阿里云 OSS 12 月外网流出 356GB/¥149，12-10 起每天 94~162GB 无法归因 | 本机 Obsidian 的 remotely-save 插件对 obsidian-wjw 桶陷入循环同步，同一文件每小时被重复下载 109 次（15.3GB/h，UA=obsidian Electron、IP=本机出口）；触发点疑为 12-10 服务器镜像全量写桶后插件变更检测失灵；已禁用插件+杀进程止血 | 已修复 | 2026-12-12 | [detail/…](detail/2026-12-12-oss-bill-spike-remotely-save-loop.md) |
| 2026-12-12 | `rclone` `bisync` `abort` | resync 轮每轮 1~3 分钟即失败，报 "Must run --resync" 但已在 resync 模式 | use_server_mod_time 激进档下两端 listing 的 modtime 语义不同（本地=真实 mtime/OSS=LastModified），rclone 默认收尾 checkSync 逐文件比对恒不等；且 rclone slog 日志未桥接，真实原因被吞 | 已修复 | 2026-12-12 | [详情](detail/2026-12-12-bisync-checksync-usmt-abort.md) |
| 2026-12-12 | `Go` `指针` `panic守卫` | runBisync 裸解引用新增的 PullConfig.UseServerModTime *bool，绕过 setDefaults 直接构造 Site 的调用方会使无 recover 的调度 goroutine panic 整个进程（审查发现潜伏缺陷，非线上故障） | 指针三态字段的非 nil 只靠「生产路径必经 setDefaults 归一」的调用距离约定，无代码级不变量保障 | 已修复 | 2026-12-12 | — |
| 2026-12-11 | `rclone` `bisync` `删除不传播` | 反向通路每轮都做全量 merge，本地删除永远推不到 OSS | Options.ResyncMode=PreferNewer 触发 setResyncDefaults 反向强制 Resync=true | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-bisync-forced-resync-no-deletion.md) |
| 2026-12-11 | `rclone` `bisync` `僵尸锁` | 进程崩溃后 bisync 每轮报 prior lock file found，永久不自愈 | MaxLock 默认 0 = basicallyforever，锁永不过期 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `watcher` `rclone` `同步停摆` | 反向通路拉起后，正向实时上传偶尔整体停掉且不报错 | event goroutine 遇 ENOENT 直接 return；无缓冲 siteStopperChan 令 SIGTERM 处理阻塞 | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-watcher-death-and-sigterm.md) |
| 2026-12-11 | `watcher` `删除传播` `误删远端` | bisync 刚裁决胜出的 OSS 版本被 watcher 立即删除 | RENAME/MOVE 的旧 key 删除未受 retire_deleted 控制 | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-watcher-death-and-sigterm.md) |
| 2026-12-11 | `rclone` `mtime` `静默回退` | 防乒乓机制整体失效，同步仍「正常」但持续刷新 LastModified | epoch 纳秒写进 mtime 元数据，rclone FloatStringToTime 溢出后静默回退 LastModified | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-mtime-epoch-ns-silent-fallback.md) |
| 2026-12-11 | `凭证` `日志泄漏` | AK/SK 可能出现在错误信息、stderr 日志与 workdir 文件名 | remote 用内联连接串构造，rclone 把连接串拼进错误与文件名 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `yaml` `配置不生效` | pull.filter_rules 手工兜底规则从未生效 | yaml tag 写成 `,flow`，实际绑定到 filterrules 字段 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `rclone` `bisync` `永久失败` | max_delete_pct 配 >100 后每轮直接报错，调和完全停摆 | rclone 语义是 0~100 百分比，超限判错且不会自愈 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `info` `竞态` `数据竞争` | /info 偶发读到撕裂的 pull 状态（同时被调度器写） | 直接 JSON 序列化含 sync.Mutex 的 PullStatus，未持锁拷贝 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `S3` `OSS` `ETag` `无限重传` | OSS 备份里同一文件每轮扫描都重传，日志刷 `checksums missmatch` | OSS ListObjectsV2 返回**大写** hex ETag，本地算小写 md5，上游 `CompareChecksum` 用裸 `!=` 比较 | 已修复 | 2026-12-11 | [详情](detail/2026-12-11-oss-etag-case-reupload.md) |
| 2026-12-11 | `S3` `OSS` `ETag` `分片` `阈值` | 5～16MB 和 ≥16MB 的文件每轮扫描都判校验不符，无限重传（10 分钟 1.66GB） | 本地按 AWS S3 规则算 ETag：5MB 分片 + md5 原始字节拼接 + `-N`；OSS 实际是 <16MB 单次 PUT（ETag=整文件 md5）、分片用**大写 hex** 拼接 | 已修复 | 2026-12-11 | [详情](detail/2026-12-11-oss-etag-algorithm.md) |
| 2026-12-11 | `watcher` `重复上传` `流量浪费` | 约 20 个 mtime 被反复改写的文件每 1～2 分钟重传一次，10 分钟 1.66GB | watcher 的 `fileWatcher` 入队前不比对远端校验和，只要 mtime 变过就无条件重传 | 已修复 | 2026-12-11 | [详情](detail/2026-12-11-oss-etag-case-reupload.md) |
| 2026-12-11 | `Go构建` `cgo` `pthread.h` `SDKROOT` | 本机 `go build`/`go test -race` 编译本仓库失败：`library 'resolv' not found` 或 `pthread.h file not found`（12-21 复发，race 链接同样报） | `xcode-select` 指向 Xcode.app 但其 SDK 缺头文件；CLT SDK 完好。修法：编译前 `export SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX26.sdk`（symlink→27.0）+ `CGO_ENABLED=1` | 已修复 | 2026-12-21 | — |
