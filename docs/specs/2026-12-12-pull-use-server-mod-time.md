# Spec: pull.use_server_mod_time 三态参数——默认激进档，可退保守档

> 状态：`implemented`（2026-12-12 落地：`PullConfig.UseServerModTime` 三态字段 + site 级 setDefaults 归一 nil→true + runBisync 按 deref 注入 ci；config 层三态单测 `TestSetDefaultsUseServerModTime`。GitHub Issues 在本仓库被禁用，spec 落 repo 文件代替）
> 日期：2026-12-12 · 关联：ADR-0005（其保守结论于 2026-12-12 被反转，见 Further Notes）

## Problem Statement

UseServerModTime（bisync 反向通路信 listing 的 LastModified 当 mtime、省掉每对象 1 次 HEAD 的开关）当前硬编码为 true（2026-12-12 上线激进档时的实现方式）。不同站点无法按需选择成本/精度权衡：

- 在意「上传时刻 ≠ 真实修改时刻」误判的站点：保守档（每对象 HEAD 拿真实 mtime）只对带 mtime 元数据的对象（本服务上传的）生效
- 单机写入站点：激进档省钱即可（~100 倍成本差）

现在改行为只能改代码重编译。

## Solution

`pull.use_server_mod_time` yaml 配置项，三态语义：

| 配置 | 行为 |
|---|---|
| 未配置（缺省） | 激进档（true）：信 listing 的 LastModified，HEAD 归零，~0.1 元/天 |
| 显式 `true` | 激进档 |
| 显式 `false` | 保守档：每对象 1 次 HEAD 拿真实 mtime（仅对带 mtime 元数据的对象生效），~7.8 元/天 |

改配置后重启服务生效（与 `interval`/`offset` 同限制——调度器捕获 `*Site` 旧值，reload 不重启调度器）。

## User Stories

1. 作为新机部署者，我不写 `use_server_mod_time` 时获得激进档，以便零成本延续 2026-12-12 的默认拍板（重部署不回归成本模式）
2. 作为站点管理员，我显式写 `use_server_mod_time: false` 退回保守档，以便 bisync 对带 mtime 元数据的对象（本服务上传的）用真实修改时间参与 newer 裁决，规避「上传时刻 > 本地真实修改时刻」类误判（如复制进 vault 保留旧 mtime 的文件）
3. 作为运维，我在同机不同站点分别配不同档位，以便按各站点写入拓扑选成本/精度权衡
4. 作为运维，我改完配置重启服务使新值生效，以便与现有 pull 参数（interval/offset）的生效语义一致，不形成「有的参数热生效、有的要重启」的混乱
5. 作为实现者，我用指针布尔承载三态（nil=未配置 / 显式 true / 显式 false），以便归一化不会把显式 false 覆盖成默认 true
6. 作为维护者，我通过回归测试锁定三态归一行为，以便后续重构不静默翻转已部署机器的成本模式（16 万次 HEAD/轮 vs 163 次 LIST/轮，~100 倍差）
7. 作为读者，我在 ADR-0005 看到 2026-12-12 反转其保守结论的记录（默认改激进）与理由，以便理解决策链
8. 作为部署者，我在切换档位后知道首轮须 `resync` 重建 `.lst` 快照基线（mtime 语义切换使旧快照全部失配），以便避免全量误判
9. 作为成本敏感的付费者，我从文档/ADR 直接读到两档的每日成本数量级，以便规划部署规模

## Implementation Decisions

- `PullConfig` 增加指针布尔字段（yaml 键 `use_server_mod_time`）：nil=未配置、非 nil=显式取值。不用普通 bool——零值 false 会把「显式关闭」与「未配置」混为一谈
- 站点级 setDefaults 归一化：nil → 默认激进档（true）。先例为该函数内 `Interval<=0 → 30m`、`MaxDeletePct<=0 → 50` 的默认值处理
- runBisync 的 `fs.AddConfig` ctx 注入段按归一后的值设 `ci.UseServerModTime`；与 DryRun/MaxDelete 同路径（2026-12-12 上线的硬编码即替换于此，默认行为不变）
- 生效语义：沿用现有限制——pull 参数改动需重启服务（reload 不重启调度器），不在本 spec 扩展热生效
- ADR-0005 补记 2026-12-12 决策反转（默认激进）与本参数运营口径（含两档每日成本数量级、切换后首轮 resync 要求）

## Testing Decisions

- 好测试标准：只测外部可观察行为（yaml 进 → 归一化后的 struct 出），不测实现内部
- 测试模块：config 层——yaml 解析 + site.setDefaults 归一化
- 覆盖三态断言：未配置 → 默认 true；显式 true 保留；显式 false 保留（防「显式关闭被归一覆盖」回归）
- 先例：config_test.go 的配置解析测试、bisync_test.go 的表驱动断言（TestBisyncOptions 透传断言风格）
- runBisync 的 ci 一行注入不单独测：与现有 DryRun/MaxDelete 透传同待遇；runBisync 连真远端，repo 无 OSS mock 设施

## Out of Scope

- reload 热生效（调度器重设计，让 `/reload` 后 pull 配置即时生效）——与 interval/offset 同限，另行立项
- 其他 rclone ci 开关的配置化泛化
- `/info` 端点暴露当前档位状态
- 两档的运行时行为验证（需真实 pull 部署，属发布后验证）

## Further Notes

- rclone 侧事实：s3 后端 listing 不返回 mtime 元数据（SlowModTime），`Object.ModTime()` 默认触发 readMetaData=每对象 1 次 HEAD；`UseServerModTime=true` 直接信 listing 的 LastModified
- 审查修正（2026-12-12，rclone v1.76.1 源码验证）：`Object.ModTime` 在无 `x-amz-meta-mtime` 元数据时**两档都回落** listing LastModified——异构客户端（手机/owncloud）上传的对象在保守档下同样回落，精度无差、兜底同 `.conflictN`；保守档的真实收益只覆盖本服务上传的对象（带元数据，按真实 mtime 裁决）。原「异构站点靠保守档保精度」的表述由此修正
- 成本背景（obsidian-wjw 桶：161,747 对象 / 8.21GB，48 轮/天）：保守档 ~7.8 元/天 vs 激进档 ~0.1 元/天（GET 单价 0.01 元/万次）
- 误裁决代价：LastModified 是上传时刻非真实 mtime；输家留 `.conflictN` 副本兜底（ConflictLoser=ConflictLoserNumber）
- 本 spec 落地后替换 2026-12-12 上线的硬编码实现（行为等价：默认仍激进）