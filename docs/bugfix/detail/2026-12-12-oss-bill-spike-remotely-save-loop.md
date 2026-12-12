# 2026-12-12 OSS 流量暴增 356GB：Obsidian remotely-save 循环下载

## 现象

- 阿里云 OSS 12 月账单：外网流出 356.14GB，¥149.18（占当月费用 100%）
- 12-01~09 基线 ¥1~4/天 → 12-10 ¥47.24（94GB）→ 12-11 ¥81.10（162GB）→ 12-12 半天 ¥3.06
- 上传免费、请求费 ¥0、存储 ¥0——纯流出流量问题
- 自有基础设施（本机 s3sync、owncloud 服务器）可证明的下载合计仅 ~4GB，~350GB 无法归因

## 排查手法（可复用）

1. **消费明细定位计费项**：导出消费 CSV，按（产品,计费项）聚合 → 100% 是"外网流出流量"，按天看爆发点 12-10/12-11。
2. **排除自有设备**：本机 s3sync 91MB 日志 0 下载（代码无下载路径）；服务器 s3sync 无 pull 配置、无 rclone 日志。
3. **开 OSS 访问日志（PutBucketLogging）取证**：
   - 建日志桶 `wjw-oss-accesslog`（同账号同 region 必须）+ 30 天生命周期
   - 8 个广州桶全部开启，TargetPrefix=`accesslog/<bucket>/`
   - **投递延迟约 3 小时**（04:00 段日志 08:11 才落地），别在 1 小时内下结论"没生效"
4. **日志解析（关键坑）**：OSS 日志行 UA 含空格，固定列号全漂移。用 `awk -F'"'` 引号切分：
   - `$1`=IP+时间前缀、`$3`内按空格 split 得 `status/bytes/reqtime`
   - `$6`=UA、`$12`=LoggingFlag、`$14`=Requester（UID）、`$16`=Operation、`$18`=Bucket、`$20`=Object
5. **三重对账定位真凶**：
   - 桶维度：obsidian-wjw 占该时段 96%（15.3GB/22047 req）
   - IP 维度：14.145.25.80 独占 → `curl -4 ifconfig.me` 实测=本机 IPv4 出口（本机默认 IPv6 出口，curl 不带 -4 会误排除自己！）
   - UA 维度：21473/22047 = `obsidian/1.8.9 Electron Macintosh`（Remotely Save 用浏览器 fetch，UA 是 Electron 默认值；s3sync 的 aws-sdk-go-v2 只有 400 req，安静）
6. **重复度确认**：同一 `.pack` 文件被拉 109 次/小时、docx 108 次——每 1~2 分钟一轮、每轮 ~87MB，循环非增量。

## 根因

本机 Obsidian（JiaweiWu vault）的 remotely-save 插件对 obsidian-wjw 桶陷入循环同步：
每轮把同一批文件判定为"需要下载"（变更检测状态未能正确记录，疑与 multipart-ETag 非 md5 语义同类问题），下载后下一轮又重拉。

**触发点推断**：12-10 owncloud 部署 obsidian-mirror 首轮全量写桶 3.31GB/9.5 万对象 → 插件开始大规模同步 → 陷入循环。12-10 账单爆发点吻合。

## 修复与验证

- 止血：`community-plugins.json` 移除 `remotely-save`（备份 `community-plugins.json.bak-20261212`）+ killall Obsidian
- 验证（访问日志实证）：obsidian-wjw 桶逐小时流出 15.3→20.7→21.3→21.1GB/h 持续加速，最后密集请求停在 **08:34:03**（killall 后传输收尾时刻），此后归零；当天 04:00-08:34 已烧 91.4GB（≈¥45.7）

## 遗留

- jiaweiwu、teable-oss 桶 ACL public-read，匿名可下载（非本案主因，建议收紧为 private——teable-oss 需先确认 Teable 应用依赖）
- remotely-save 若要恢复使用：需重建其本地同步状态（删除 `.obsidian/plugins/remotely-save/` 下 local db 后重新全量同步一次），或改用其他同步方案
- 访问日志基础设施已就位（8 桶 + 日志桶 + 30 天清理），后续异常可快速取证
