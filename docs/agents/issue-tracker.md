# Issue tracker: GitHub（正式）+ 本地草稿（双轨）

本仓库 issue 双轨制：

- **正式跟踪源 = GitHub Issues**（`gh` CLI）。triage / to-prd / qa 只读写这里。
- **本地草稿区 = `.scratch/<feature>/` markdown**。探索性想法、还没定要不要做的工作先写这里，不上 GitHub。

规则：草稿一旦确认要做、要跟踪闭环，就转成 GitHub issue。同一件事两边不重复记。

## GitHub 约定

- 建：`gh issue create --title "..." --body "..."`（多行 body 用 heredoc）
- 读：`gh issue view <number> --comments`
- 列：`gh issue list --state open --json number,title,body,labels,comments ...`
- 评论：`gh issue comment <number> --body "..."`
- 打/摘标签：`gh issue edit <number> --add-label "..."` / `--remove-label "..."`
- 关闭：`gh issue close <number> --comment "..."`

仓库由 clone 内 `gh` 自动从 `git remote -v` 识别。

## 外部 PR 也算需求入口：yes

外部 PR（`authorAssociation` ∈ CONTRIBUTOR / FIRST_TIME_CONTRIBUTOR / NONE）进同一 triage 队列、用同一套标签：

- 读：`gh pr view <number> --comments`、`gh pr diff <number>`
- 列：`gh pr list --state open --json number,title,body,labels,author,authorAssociation,comments`，只留外部作者（排除 OWNER / MEMBER / COLLABORATOR）
- 自己人（OWNER 等）的进行中 PR 不动。

Issue 与 PR 共用编号空间：裸 `#42` 先 `gh pr view 42`，失败回落 `gh issue view 42`。

skill 说「发布到 issue tracker」= 建 GitHub issue；说「取对应工单」= `gh issue view <number> --comments`。