# bisync 每轮强制 resync，删除永不传播

- 日期：2026-12-11
- 状态：`待验证`
- 最后更新：2026-12-11
- 影响范围：`service/bisync.go`（反向通路调度）、`docs/adr/0003` 删除传播设计
- 症状标签：`rclone` `bisync` `删除不传播`
- 现象：反向通路「看起来正常」（每轮成功、文件也拉下来了），但本地删除的文件下一轮又从 OSS 拉回，`max_delete_pct` 护栏从不起作用。
- 排查路径：
  1. 读 rclone v1.76.1 `cmd/bisync/resync.go:16-23`：
     ```go
     func (b *bisyncRun) setResyncDefaults() {
         if b.opt.Resync && b.opt.ResyncMode == PreferNone {
             b.opt.ResyncMode = PreferPath1
         }
         if b.opt.ResyncMode != PreferNone {
             b.opt.Resync = true
         }
     }
     ```
  2. 初版 `bisyncOptions()` 无条件写 `ResyncMode = PreferNewer`，于是每轮 `Resync=true`，每轮都是全量 merge。
  3. 全量 merge 语义是「单侧独有文件补到对面」——本地已删、远端还存在的文件会被拉回；`--max-delete` 根本不会触发。
  4. 确认 `PreferNone` 是 `ResyncMode` 零值（`cmd/bisync/resolve.go:22` `PreferNone Prefer = iota`），所以常态轮不赋值即为非 resync。
- 根因：`ResyncMode` 一旦不是 `PreferNone`，rclone 就反向把 `Resync` 置 true；这是「设了裁决策略 = 顺便要 resync」的隐式耦合，与直觉相反。
- 修复：`43c4159`。`service/bisync.go` `bisyncOptions()` 只在 `pull.resync=true` 时才设 `ResyncMode=PreferNewer`；常态轮保持零值。新增 `TestBisyncOptions` 断言常态轮 `ResyncMode==PreferNone && !Resync`、`pull.resync=true` 时 `PreferNewer && Resync`。
- 验证：单测通过（`go test ./...` 36 passed）。真实桶 dry-run 与「删一个文件观察一轮是否传播」待部署验证，故状态为 `待验证`。
- 复发记录：—
