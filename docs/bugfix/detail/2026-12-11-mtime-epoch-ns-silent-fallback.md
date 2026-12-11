# mtime 元数据写成 epoch 纳秒，rclone 解析溢出后静默回退 LastModified

- 日期：2026-12-11
- 状态：`待验证`
- 最后更新：2026-12-11
- 影响范围：`service/s3.go` `mtimeMetadata`、ADR-0002 防乒乓机制
- 症状标签：`rclone` `mtime` `静默回退`
- 现象：上传带 `mtime` 元数据后，bisync 仍频繁判定远端更新并反复拉取；没有任何错误日志。
- 排查路径：
  1. rclone s3 后端读 mtime：键 `metaMtime = "mtime"`，值走 `swift.FloatStringToTime`，即 **swift 定点秒**（形如 `1733900000.123`）。
  2. 初版写入 `strconv.FormatInt(fi.ModTime().UnixNano(), 10)`（19 位整数）。`FloatStringToTime` 解析纳秒会溢出 int64 的秒分量，返回 error。
  3. rclone 读到解析失败的元数据时**静默回退**对象 LastModified，不报错 → 远端 modtime 与本地永远不一致 → 每轮都被判为「远端更新」。
  4. 用 `swift.TimeToFloatString` / `FloatStringToTime` 做往返解析确认格式。
- 根因：元数据格式与 rclone 解析器不匹配，且失败路径是静默的——没有报错，只有行为退化。
- 修复：`43c4159`。`service/s3.go` 改为 `map[string]string{"mtime": swift.TimeToFloatString(fi.ModTime())}`；`TestMtimeMetadata` 断言值等于 `swift.TimeToFloatString`、键为小写 `mtime`、且能被 `swift.FloatStringToTime` 往返还原。
- 验证：单测通过。真实 OSS 上「上传 → 用 rclone 列远端 modtime」的端到端确认待部署验证（OSS 可能把元数据头映射成 `X-Oss-Meta-*`，需实测），故状态 `待验证`。
- 复发记录：—
