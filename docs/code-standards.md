# s3sync-service 代码规范（三振晋升唯一落点）

改代码前先读本文件。规则分两类来源：

- **初始基线**：owner 2026-12-12 决定（随双环闭环基座一次性落地）。
- **三振晋升**：`docs/bugfix/README.md` 中同症状标签教训在 **≥3 个不同日期** 复发 → 夜间复盘 Agent 出提案（追加到 `docs/agents/retro-log.md` 提案收件箱）→ 人批准后写入本文件，能写成守卫测试的必须配测试。
- 晋升后的规则**仍在夜间复盘抽查范围**（晋升不是终点，是每次复盘仍要核的对象）。
- 首批候选：`rclone` 标签（已见 2026-12-11、2026-12-12 两个日期，差 1 天触发）。

## 验收门禁（快环）

1. `make test`（含 `-race`）全量绿才算过。被 CI 取消的 run **不算过**（看 attempt 再下结论）。
2. 红在 master = 当下即 bug：先修红或 revert，`git bisect` 定位后再继续交付；不许「先发再说」。
3. 修复类 PR 必带「没有此修复会红」的回归测试（先红后绿）。
4. 涉及桶行为/同步语义的改动，跑 `make e2e`（真桶探针；无凭据时 SKIP 不算过，需人工补跑）。

## commit 契约

1. 一个 commit 一个目标；两个问题分开提交，revert 才能只回退一个。
2. commit body 记录：跑了什么（命令+结果摘要）+ 哪个测试没有本修复会红。事后复盘靠它，不靠聊天记录。
3. commit 前 `git show --stat HEAD` 自查：只含本变更的文件（本仓曾发生他人 142 个暂存文件被卷入提交）。
4. 会话隔离：worktree/暂存区归创建它的会话；绝不 commit 其他会话的文件。

## MR/合并口径（自动化边界与发布路径）

1. Agent 自动到开 MR 为止：建分支、跑门禁、契约 commit、push、开 MR、盯 CI、rebase 解冲突。**merge 决定永远是人**；人批准后 agent 可代跑 merge 命令（PR #6 即此形态）。
2. MR 目标分支恒为 master：由部署拓扑（单交付物）决定，写死在规范，agent 无临场选择权。
3. 环境路径：`make e2e` 真桶探针 = 测试环境；rebuild 本机 LaunchAgent 常驻实例 = 进生产（操作面禁 agent 碰，发布权在人）。
4. CI 空转回退条款：GitHub Actions 未启用期间（2026-12-12 待决事项），merge 前以「本地 `make test` 全量绿 + 结果写进 commit body」为等价验收；CI 启用后本条作废。

## 测试规则

1. 测试不绑固定端口/固定路径：用临时端口（2026-12-12 的 9350/8090 冲突即此类，测试在本机常驻实例在跑时集体假红）。
2. 单测不碰网络与真实桶；桶语义留给 e2e 探针层。
3. 就绪轮询代替固定 sleep；时间断言两边留余量，测状态不测时长。
4. 测试自起自收：goroutine、监听器、临时文件用完即清。

## Agent 操作面

允许：`make test`/`make build`/`make e2e`、读 git 与日志、写 `docs/`、只读状态口（`/info`、`/healthz`、`s3sync-status`）。

禁止：
- 生产桶写、生产库 DDL（全局硬规则，闭环不豁免）；
- LaunchAgent 增删改（含本服务与复盘任务的 plist）；
- 直推 master（一律 PR + CI green + 人验收）；
- 凭日志猜运行状态——只走 `/info`、`s3sync-status`、`test_data/valid_config.yml` 三个口。
