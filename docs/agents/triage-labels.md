# Triage 标签

五个 triage 角色到本仓库 GitHub 标签的映射（全用默认名）：

| mattpocock/skills 角色 | 本仓标签 | 含义 | 现状 |
|---|---|---|---|
| needs-triage | needs-triage | 待维护者评估 | 缺，首次用前 `gh label create needs-triage --description "Maintainer needs to evaluate this issue"` |
| needs-info | needs-info | 等报告者补充信息 | 缺，首次用前补建 |
| ready-for-agent | ready-for-agent | 已完全说明，AFK agent 可直接做 | 已有 |
| ready-for-human | ready-for-human | 需要人实现 | 缺，首次用前补建 |
| wontfix | wontfix | 不做 | 已有（GitHub 默认） |

skill 提到某角色（如「打 AFK-ready 标签」）时用本表右列字符串；标签不存在就先 `gh label create` 再 `gh issue edit --add-label`。