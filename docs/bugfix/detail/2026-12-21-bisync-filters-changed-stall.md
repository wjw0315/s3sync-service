# bisync filters 文件与基线不一致 → 拉取停摆 3 天

- **日期**：2026-12-21（故障起点 2026-12-18 10:45）
- **症状**：`/api/sites` PULL `last_duration:"0s"`、`last_error:"bisync aborted"`，每轮秒败；OSS 侧 12-18 后的新增内容（40 项）拉不到本机，无任何显眼报错。
- **与 12-14 wedged 的区别**：那次是基线 listings 缺失（超时轮打断所致）；这次基线完好，是 **filters 文件与基线记录不一致**——同族不同因，均属「rclone 只会反复要求 `must run --resync`、永不自愈」类。

## 根因链

1. 12-18 10:30:42 一轮成功重建 bisync 基线（workdir 记录当时 filter 的 md5 `9887a2bd…`）。
2. **10:31:58 config.yml 被编辑**（mtime 实证，改动内容未留档）→ 过滤规则输入变化。
3. 10:45 轮起，服务用新规则重写 `filter.txt`（md5 `7d8429c6…`），rclone `applyFilters` 比对失败：`filters file has changed (must run --resync)`。
4. issue #17 兜底（8e67503）只匹配「cannot find prior Path1 or Path2 listings」文案，filters 类文案不触发 → 每轮 `--resilient` 重试、每轮秒败，停摆 3 天。

rclone 校验源码（v1.76.1 `cmd/bisync/cmd.go applyFilters`）三个要点：
- 非 Resync 轮：`filter.txt.md5` 文件不存在 → `filters file md5 hash not found`；存在但 `string(wantHash) != gotHash` → `filters file has changed`。**wantHash 是文件原样字节，比较含换行符**。
- Resync 轮：跳过校验，并把当前 filter 的 md5 写回 `filter.txt.md5`。
- 校验发生在 prior listings 检查**之前**——只删 workdir 走不到「基线缺失」分支。

## 恢复手法（已实测，36 秒重建基线）

前提：服务在跑、无轮执行（`PULL.running:false`）。

```bash
B=~/.local/state/s3sync-service/bisync/JiaweiWu-vault
# 1. 旧 workdir 整体移走备份（残留 .lck 一并清掉）
mv $B $B.broken-$(date +%Y%m%d)
# 2. 触发一轮：会以 "filters file md5 hash not found" 秒败，但服务已在
#    新 workdir 重写 filter.txt——失败没关系，要的就是这个文件
curl -X POST -H 'X-Requested-With: XMLHttpRequest' http://127.0.0.1:8090/api/sites/JiaweiWu-vault/pull
# 3. 补 md5。坑：md5 -q 输出带换行，rclone 是原样字节比对（string(wantHash)），
#    带换行永远不相等，必须 printf 去换行
printf '%s' "$(md5 -q $B/filter.txt)" > $B/filter.txt.md5
# 4. 再触发一轮：md5 校验过 → prior listings 缺失 → 服务自动 resync 兜底
curl -X POST -H 'X-Requested-With: XMLHttpRequest' http://127.0.0.1:8090/api/sites/JiaweiWu-vault/pull
```

兜底 resync（PreferNewer 双向取新）→ 基线重建 + filters md5 自动写回（rclone Resync 分支）。实测 36 秒完成。验证：日志「自动 resync 兜底成功」、`last_error` 清空、新旧 `path2.lst` 对比新增文件已落本地（本次 40 项全中）。

## 防复发（本次代码修复）

`bisync_recovery.go` 兜底触发面从「基线缺失」扩至全部三类 must-run-resync 文案（基线缺失 / filters changed / filters md5 缺失），配置里改过滤规则后下一轮自动 resync，不再停摆。测试：`TestIsResyncRequiredMsg` 覆盖三类文案与反例（`cannot find prior lock file` 僵尸锁**不**触发——那是 12-11 另一类问题，不能盲目 resync）。

## 遗留观察

- 12-18 config.yml 具体改了什么无法考（无备份）；若用户常改过滤规则，兜底 resync（PreferNewer）语义是「取新者胜」，不会按新规则删除已同步文件——改规则想要立即生效排除需人工确认。
