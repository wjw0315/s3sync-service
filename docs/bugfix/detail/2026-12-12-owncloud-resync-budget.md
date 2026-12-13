# 服务器 resync 轮"假死"：copy 阶段磨穿 2h 轮预算

- 日期：2026-12-12
- 症状标签：`bisync` `resync` `goroutine-dump` `轮预算`
- 状态：已修复（12h 预算下 12-13 08:00 槽位轮 08:11:36 完成，11m36s，基线 59,931 条/侧建成；config 已回落 `interval: 6h` + `resync: false` + `systemctl enable`；14:00 起常态轮，常态轮耗时待观测定终值）

## 现象

owncloud 服务器（2C2G VPS，→ 广州 OSS 283ms RTT / 33% 丢包）部署当晚：

- 20:00 与 22:00 两轮 resync 的 `.path1.lst-new` / `.path2.lst-new` 停在 60 字节（仅头行）40+ 分钟，形似 listing 死锁；
- 进程 CPU 35.7%（2h 平均）、RSS 428MB、13 条到 OSS 的 ESTABLISHED 连接——**不是挂死，在干活**；
- journal 无轮级日志（rclone 桥接日志在 listing/copy 期间本来就安静）。

## 定位手法（可复用）

Go 服务卡死但进程活着 → **SIGQUIT 取 goroutine 全栈**（journal 自动收）：

```bash
M=$(systemctl show -p MainPID --value s3sync.service)
kill -QUIT $M          # dump 落 journal，Restart=always 自动拉起
journalctl -u s3sync.service --since "<时间>" --no-pager -o cat > /tmp/gdump.txt
```

注意 `pgrep -f` 会误匹配 ssh 远端命令行自身，取主 PID 用 `systemctl show -p MainPID`。

## 根因（dump 实证）

栈顶不是 listing，而是 **copy 流水线**：

```
service.bisync.go:417 → bisync.Bisync → runLocked → resync (resync.go:125)
  → resyncDir (queue.go:296) → march → sync → operations.Copy
  → aws-sdk s3 HeadObject ×12 并发在飞
```

三个认知修正：

1. **resync 模式的 `.lst-new` 是收尾产物**——先 march/比对/复制（慢的都在这），最后才写基线清单并 rename。60 字节 ≠ 卡在 listing，≠死锁。
2. 链路决定耗时：march 对 57k 对象做逐个 HEAD（12 并发），283ms RTT × 33% 丢包 × aws-sdk 重试退避，单 HEAD 尾延迟秒级；叠加 GB 级双向传输（服务器 mtime 为 12-10/11 下载时刻，普遍新于 OSS 历史 LastModified → 大规模重传）。
3. **调度 goroutine 还叠加了 watcher 启动全量 walk**（`radovskyb/watcher.Start→retrieveFileList`，服务每次启动全量走 vault，含 node_modules 的 13 万+ inodes）抢 2C2G 的 CPU/磁盘。首轮 walk 无竞争时约 10 分钟，与 bisync 轮并发时被拖到小时级。

## 修复

- `interval: 2h → 12h`（临时）：轮预算 = interval-1m = 11h59m，装得下首轮 resync（含全量 churn）。
- **槽位注意**：`nextSlot` 用 `now.Truncate(interval)`（bisync.go:145），Truncate 是绝对时间网格（UTC 纪元 12h 倍数），在 +08:00 时区落地为 **08:00/20:00** 而非 00:00/12:00——12h 档实际起跑槽位是 08:00（当晚部署服务 22:51 启动，下一槽即次日 08:00）。
- 基线建成（journal 出现 `bisync 本轮完成`）后回落 6h，再观测常态轮耗时定终值。

## 遗留观察点

- 常态轮（无 resync）在服务器链路上的耗时若仍 >5h，考虑给 rclone 侧 fsLocal/fsOSS 调并发/超时参数，或用 `use_server_mod_time` 语义减少逐对象 HEAD；**实测：12-13 14:00 首轮常态轮 7m6s，6h 档预算绰绰有余，确认可用、无需调参**；
- watcher 启动 walk 含 node_modules（IsExcluded 只挡上传，不挡 walk）——服务器侧每次重启都有 10~40 分钟纯 walk 开销，若成痛点再评估 walk 层过滤；
- resync 轮与对端（Mac 30m 轮）同时跑会产生回潮-修正乒乓（内容安全、流量浪费），见 `2026-12-12-owncloud-stale-file-regression.md`。
