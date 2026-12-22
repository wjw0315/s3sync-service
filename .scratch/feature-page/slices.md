# OWN-5 功能页面 — 切片清单（to-issues 产物）

> 路径标准：本文件按 `docs/agents/issue-tracker.md` 双轨制存于 `.scratch/<feature>/`（本地草稿区）。
> 正式跟踪源 = GitHub Issues；待 `gh` 凭据恢复后按下文模板建 issue，建成后此处草稿按「同一件事两边不重复记」清理。
> 需求提案/原型等 pmspec 文档在 `docs/需求/changes/feature-page/`，与切片文档分区，不混放。

状态总览：切片①②均已完成（分支 `jiaweiwu/own-5-feature-page`）。

## 切片①：手动触发 API + 单轮互斥 + 站点脱敏配置视图

- 状态：✅ 完成（commit `8419631`）
- Blocked by: None — can start immediately

### What to build

三个手动触发端点，把既有自动化通路各推进一轮：推送 = 重新 listing + 全量扫描上传（复用实时上传通路与启动期通道）；拉取 = 一轮 rclone bisync 调和（不做单向 copy，保护 bisync 基线）；备份 = 一轮 restic 备份周期（快照 + 保留清理）。手动轮与定时轮共用单轮互斥守卫（原子 CAS），先到者跑、后到者让路——手动返回 409、定时轮记日志跳过本槽。另加 `GET /api/sites` 脱敏站点视图：页面展示字段（名称/模式/桶/前缀/本地路径/保留策略）+ 各通路状态快照；access_key、secret_access_key、backup.password 永不出现在响应。

### Acceptance criteria

- [x] 三端点：可用站点 202 受理，已在跑 409，无此能力/无此站点 404
- [x] 手动轮与定时轮互斥：并发触发只有一个执行（CAS 竞争单胜者，有测试）
- [x] 定时轮遇手动轮进行中跳槽不执行轮体（LastRun 恒空，有守卫测试）
- [x] `/api/sites` 响应经脱敏硬断言：五个密钥值均不出现（有测试）
- [x] reload 后旧触发注册被清理，新站点重新注册
- [x] `go test -race ./...` 全量通过

## 切片②：内嵌控制台页面 + 文档

- 状态：✅ 完成（commit `b6ce1c1`，评审修正 `a3a99c9`）
- Blocked by: 切片①

### What to build

go:embed 单文件控制台页挂 `GET /{$}`（二进制单文件自带页面，无外部资源）：管理端壳（侧边栏总览 + 同步日志/设置「规划中」占位 + 顶栏状态），站点卡含模式徽章、通路 circuit 视图（上行/调和/备份，进行中流动、失败红标）、脱敏 facts、手动触发按钮 + 二次确认弹窗（含 OSS 费用提示）。数据源 5s 轮询 `/api/sites`；触发 POST 带 `X-Requested-With` 头（服务端校验，缺失 403，阻断跨站 simple request）；409 → busy toast；断连 → 横幅 + 保留最后已知状态；深浅色跟随系统。文档：docs/http-server.md 补控制台与触发 API 说明（含威胁边界）。

### Acceptance criteria

- [x] 根路径返回嵌入页面，Content-Type text/html（embed + 路由有测试）
- [x] 触发链实测：确认弹窗 → 202 → 按钮转圈 + 通路 running → 完成/失败 toast；409 busy toast 自动消失
- [x] 无 X-Requested-With 的触发请求 403（有测试）
- [x] 断连保留最后已知状态并显示重连横幅（实测）
- [x] 深浅色跟随系统、reduced-motion 支持、全程 textContent 无 innerHTML
- [x] `go test -race ./...` 全量通过（104 个）

## 评审记录

独立评审（2026-12-21）结论 BLOCK，修正提交 `a3a99c9` 后全绿：

- HIGH 测试数据竞态：pull 重试轮 fake 用 channel 自证执行，cleanup 不再与后台 goroutine 竞态
- MEDIUM 触发端点 CSRF 头校验（上文的 X-Requested-With 即此项落地）
- MEDIUM 定时轮跳槽守卫测试（上文的守卫测试即此项落地）
- LOW×3 已修：页面 running 状态优先于上轮错误残留、pending 嵌套结构、测试 goroutine 泄漏
- LOW×3 记录不修：reload 窗口 409 误报（低危窗口）、页面 5s 全量重建 DOM（可接受）、config 全局指针并发读（既有模式，远期 atomic.Pointer）

## 建 issue 模板（凭据恢复后用）

两个 GitHub issue（label: ready-for-agent 需先补建），Body 按上文 What to build / Acceptance criteria / Blocked by 字段拆分，标题建议：

1. `手动触发推送/拉取/备份 API + 单轮互斥 + 站点脱敏配置视图（OWN-5 切片①）`
2. `内嵌控制台页面 + 触发 API 文档（OWN-5 切片②）`
