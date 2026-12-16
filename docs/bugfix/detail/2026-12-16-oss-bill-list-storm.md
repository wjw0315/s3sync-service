# 2026-12-16 OSS 日账单 60-70 倍：bisync 目录级 LIST 风暴 + 大文件 ETag 失配重传（OWN-4）

## 现象

- 工单 OWN-4：三台机器（双 Mac + owncloud 服务器）部署 s3sync 后，OSS 日账单比
  以前直接用 Obsidian remotely-save 插件时代高 **60-70 倍**。
- 访问日志（wjw-oss-accesslog，12-12 事故时已建好）实测：
  - 平稳时段双 Mac 合计 **117,768 次 GetBucket/小时 ≈ 283 万次/天**（读请求费）；
  - 每小时稳定流出 ≈0.33GB，全是 listing 响应体 → ≈8GB/天（外网流出流量费）；
  - 服务器每个 6h 槽位下载 ≈0.29GB，其中 **190.4MB 的 pack-c6ddd022 每 slot
    原样重复下载**（12-15 14:00 与 20:00 字节数完全相同）——纯循环流量。

## 账单构成拆解（按广州公共价格估算，与 60-70 倍口径吻合）

| 计量项 | 日量 | 估算费用 |
|---|---|---|
| GetBucket 读请求 | ≈283 万次/天 | ≈¥2.8 |
| listing 响应体外网流出 | ≈8-16GB/天 | ≈¥4-8 |
| 服务器重复下载 pack | ≈1.2GB/天 | ≈¥0.6 |
| 存储 7.5GB / PUT 请求 | — | ≈¥0.04 |
| 合计 | — | ≈¥7-11/天（插件时代 ≈¥0.1-0.2/天） |

## 根因一：march 逐目录 LIST（费用主因）

- rclone march 默认按目录逐个 `GET /?delimiter=/&prefix=<dir>/` 游走整棵目录树，
  **不是**一次递归分页 LIST。vault（含 .git、嵌套 git 仓库）目录数 ≈4900，
  即每轮 bisync ≈4900 次 GetBucket（12-13 的注释按 163 次/轮估算，实测差 30 倍）。
- 双 Mac `pull.interval: 5m` → 12 轮/h × 4900 ≈ 58,884 次/h/Mac。
- 每轮 listing 传输全量 key XML ≈22-27MB（95k 对象），响应体也计外网流出。
- 修复：`ci.UseListR = true`（--fast-list 的库模式等价）→ march 走 ListR 递归
  分页（95k 对象 ≈96 次/轮），请求数降 ~50 倍；listing 字节数不变（key 数据
  本身要传），**流量杠杆是 interval**。

## 根因二：双上传路径 ETag 语义不一致（大文件重传循环）

- watcher/backup 路径（s3.go transfermanager）：PartSize=5MB、阈值 16MB，
  ≥16MB multipart，ETag 带 `-N` 后缀；CompareChecksum（local.go）按同一套算。
- rclone bisync 复制路径：s3 后端默认 `UploadCutoff=200Mi`，16~200MB 文件走
  **单次 PUT**，ETag 为整文件 MD5、无 `-N` 后缀 → CompareChecksum 恒失配 →
  watcher 每 scanner 轮重 PUT → 远端 LastModified 被刷新 → 服务器 bisync
  （PreferNewer + use_server_mod_time）判定远端更新 → 每 slot 重复下载同一 pack。
- 修复：configureRcloneRemote 显式 `UPLOAD_CUTOFF=16Mi` + `CHUNK_SIZE=5Mi`，
  与 local.go 的 uploadMultipartThreshold/uploadPartSizeBytes 成对。
  **两处阈值任何一侧单独改动即失配**（local.go 已有同款警告注释）。

## 排查手法（可复用）

1. 日志桶还在 → 直接 LIST `accesslog/obsidian-wjw/` 下载目标时段，按
   `split('"')`：$1=IP+时间、$2=请求行、$3=`status bytes_sent reqtime`、
   $16=Operation、UA 在 $6。
2. 聚合维度顺序：按小时总量 → 按 Operation 分 GET/PUT 类 → 按 Remote IP 归机
   （14.145.x=Mac#1、120.230.x=Mac#2、46.17.40.191=服务器）→ 按 key 找重复。
3. 平稳时段的"恒定小时值"（117,768 req/h）= 周期任务的指纹，直接反推单轮成本：
   117,768 / 2 Mac / 12 轮/h ≈ 4,907 次/轮 = 目录树规模。
4. OSS v1 签名坑：canonical resource 只拼**子资源**（logging/acl 等），
   `max-keys/prefix/marker/delimiter` 不参与签名——拼进去必 SignatureDoesNotMatch。
   桶必须用三级域名 `{bucket}.oss-xx.aliyuncs.com` 访问。

## 修复与验证

- 代码（本 PR）：`applyBisyncCtxOverrides` 里 `ci.UseListR=true`；
  configureRcloneRemote 增加 UPLOAD_CUTOFF/CHUNK_SIZE。回归测试：
  `TestApplyBisyncCtxOverrides`（缺 UseListR 即红）、
  `TestConfigureRcloneRemote` 扩展两键断言（缺对齐即红）。
  `CGO_ENABLED=0 go test -race -count=1 ./...` 93 通过。
- e2e 真桶探针无专用测试桶凭据，SKIP 未跑，**合并部署后需人工补跑**。
- 部署后观察口径：`s3sync-bill-watch --tail`（写入量）+ 访问日志小时聚合
  （GetBucket 应从 ~11.7 万/h/Mac 落到 ~1.2 千/h/Mac；同 pack 不再每 slot 下载）。

## 残余与后续决策（不在本 PR）

1. listing 流量随轮次线性：`pull.interval` 5m→30m/1h 是流量主杠杆（用户决策）。
2. vault 内 `.git`/嵌套 git 仓库既是目录数大头又是 churn 大头，是否从同步范围
   排除属需求决策；若排除，三端 exclusions+filter_rules 必须同值（部署 memory
   硬约束），且首轮要 resync 重建基线。
3. `ETag` 症状标签第 3 个不同日期（12-11×2 + 12-16）→ 三振晋升条件达成，
   待夜间复盘出提案（候选规则：双上传路径阈值必须成对定义单一常量源）。
