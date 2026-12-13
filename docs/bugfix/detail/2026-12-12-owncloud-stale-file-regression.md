# 服务器旧版文件经 bisync 回潮，撤销已完成的止血

- 日期：2026-12-12
- 症状标签：`bisync` `remotely-save` `回潮` `Obsidian` `PreferNewer`
- 状态：已修复（12-13 14:00 首轮常态轮把干净版拉到服务器 vault：三端 md5 `30d8daab…` 一致、remotely-save 计数 0、7m6s 完成、无残留锁，全链路闭环）

## 现象

12-12 下午在本机 Mac vault 禁用 remotely-save 插件止血（删除 `community-plugins.json` 里的 `"remotely-save",`，当日 OSS 流量事故的处置，见 `2026-12-12-oss-bill-spike-remotely-save-loop.md`）。晚 20:00 Mac 侧 bisync 常态轮跑完后，Mac 本地的 `community-plugins.json` **又变回含 remotely-save 的旧版**（本地 mtime 变成 19:45:26 = OSS LastModified）。止血被撤销。

## 根因链

1. owncloud 服务器 vault 里躺着 12-10 旧 puller 拉下来的**止血前旧版** community-plugins.json。
2. 19:34 新部署的 s3sync-service 服务器侧 watcher 初始扫描：OSS 上 Mac 下午推的干净版 ETag 与服务器本地旧版 md5 不一致 → ETag 门放行 → **19:45:26 把旧版上传 OSS**（watcher 只比 ETag，没有"谁更新"的概念）。
3. 上传改写 OSS 对象 LastModified = 19:45:26，比 Mac 本地文件的 mtime 更新。
4. Mac 20:00 bisync 轮：PreferNewer 判 OSS 侧更新 → 旧版拉回 Mac。止血被无声撤销。

本质：**双端内容分叉后只在一端（Mac）做止血，另一端（服务器）残留旧版本就会经"上传改写 mtime → mtime 裁决回潮"闭环打回来**。bisync 的 PreferNewer 裁决的是 mtime，不是内容正确性。

## 修复与验证

- 修复：Mac 侧再次 Edit 删除 `"remotely-save",`，Mac watcher 20:19:11 推干净版上 OSS。
- 验证：OSS ETag `30D8DAAB…` == 本地 md5 `30d8daab17f30d5fc04d6c06856d44bb`，双侧一致；Mac `killall Obsidian` 后未复发。
- 服务器侧旧版文件待服务器 resync 基线轮（12h 预算）把 OSS 干净版拉下来后自然收敛；收敛前每次服务器服务重启，watcher 初始扫描仍会短暂把服务器旧版推上 OSS，Mac 下一轮 30m bisync 会再修正——内容最终以 Mac 为准，无数据丢失，但有来回流量。

## 防复发要点

- **止血/修正类编辑必须双端同步做，或做完单端后立即确认对端不再持有旧版**（对端持有旧版 + watcher 无脑上传 = 回潮源）。
- 判定"回潮"的指纹：本地文件 mtime 突变为某个整分钟级时间戳且恰等于 OSS LastModified（bisync 拉回会保留远端 meta mtime 或用 LastModified 落盘）。
- 服务器 vault 与 OSS 对账可用 `ossutil ls` + 本地 md5 批量比对，快速找出"服务器残留旧版"清单。

## 二次事故：Obsidian 退出时内存态覆写（12-12 20:42:58）

20:19 修复落地时 **Obsidian 仍在运行**。20:42:58 Obsidian 正常退出，退出时把内存里的插件列表原样写回 `community-plugins.json`——含 remotely-save 的旧版覆盖了刚修好的干净版（md5 变 `b7bd6328…`，mtime=20:42:58）。此后经 Mac watcher → OSS → 12-13 08:00 服务器 resync 干净地传播到服务器 vault。止血被第二次无声撤销。

- 12-13 08:15 发现：先 `pgrep -x Obsidian` 确认已停 → 第三次 Edit 删行（md5 `30d8daab…`）→ Mac watcher 推 OSS，ETag `30D8DAAB17F30D5FC04D6C06856D44BB` == 本地 md5，验证一致。
- 服务器 vault 当时仍是坏版（`b7bd6328`），等 14:00 常态轮从 OSS 拉干净版收敛。

### 坑：改 Obsidian 配置文件前必须确认 Obsidian 完全退出

Obsidian 运行期间对 `.obsidian/*.json` 的任何外部编辑都是临时的——退出时它会用内存态覆写磁盘。止血/修复类改动前必须确认 Obsidian 已退出（`pgrep -x Obsidian` 无结果），否则改动会被无声撤销并顺着同步链路扩散到全端。
