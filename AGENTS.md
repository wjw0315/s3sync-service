# Agent skills

### Issue tracker

GitHub Issues 正式跟踪 + `.scratch/<feature>/` 本地草稿双轨；外部 PR 也算需求入口。见 `docs/agents/issue-tracker.md`。

### Triage labels

五角色全用默认名（needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix），缺的三个首次用时补建。见 `docs/agents/triage-labels.md`。

### Domain docs

多上下文：根 `CONTEXT-MAP.md` 索引各子域 CONTEXT.md（当前一个：数据同步域，根 CONTEXT.md）；ADR 在根 `docs/adr/`。见 `docs/agents/domain.md`。

### Code standards（验收与晋升）

改代码前读 `docs/code-standards.md`：验收门禁（`-race` 全量、取消的 run 不算过、红=当下 bug）、commit 契约、测试规则、Agent 操作面。三振晋升（同症状标签 ≥3 个不同日期）唯一落点也在该文件。

### Nightly retro（慢环）

复盘 prompt 固化在 `docs/agents/nightly-retro.md`，日志与晋升提案收件箱在 `docs/agents/retro-log.md`（头部 `reviewed-through` 标记保证幂等续跑）。复盘只写 docs，晋升只出提案等人批准。