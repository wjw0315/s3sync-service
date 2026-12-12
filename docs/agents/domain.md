# 领域文档

engineering skills 探索本仓库前先读：

- 根目录 `CONTEXT-MAP.md` — 多上下文索引。当前上下文：数据同步域 → 根 `./CONTEXT.md`。新上下文建 `docs/contexts/<name>/CONTEXT.md` 并登记进 MAP。
- 根 `docs/adr/` — 系统级架构决策（ADR-0001~0005）。本仓库无按上下文分拆的 `src/*/docs/adr/`。

文件不存在时静默继续，不提示缺文件、不建议先建；`/domain-modeling` 在术语/决策真正落定时才惰性创建。

## 用词跟术语表

输出命名领域概念（issue 标题、重构提案、假设、测试名）时用 `CONTEXT.md` 定义的术语，不要漂移到术语表避开的同义词。概念不在表里 = 你在发明项目不用的语言（重新考虑），或真有空缺（记下给 `/domain-modeling`）。

## 与 ADR 冲突要显式标出

输出与现有 ADR 矛盾时不静默覆盖，明说，如：与 ADR-0007（xxx）矛盾——但值得重开，因为……