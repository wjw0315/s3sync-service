# s3sync-service 问题记录

本目录是 bug 修复的唯一索引。排查新问题前先搜这里：

```bash
grep -inE '<症状关键词|技术关键词>' docs/bugfix/README.md
grep -rl '<关键词>' docs/bugfix/detail/
```

| 日期 | 症状标签 | 现象（一句话） | 根因（关键词） | 状态 | 最后更新 | 详情 |
|------|---------|--------------|--------------|------|---------|------|
| 2026-12-11 | `rclone` `bisync` `删除不传播` | 反向通路每轮都做全量 merge，本地删除永远推不到 OSS | Options.ResyncMode=PreferNewer 触发 setResyncDefaults 反向强制 Resync=true | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-bisync-forced-resync-no-deletion.md) |
| 2026-12-11 | `rclone` `bisync` `僵尸锁` | 进程崩溃后 bisync 每轮报 prior lock file found，永久不自愈 | MaxLock 默认 0 = basicallyforever，锁永不过期 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `watcher` `rclone` `同步停摆` | 反向通路拉起后，正向实时上传偶尔整体停掉且不报错 | event goroutine 遇 ENOENT 直接 return；无缓冲 siteStopperChan 令 SIGTERM 处理阻塞 | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-watcher-death-and-sigterm.md) |
| 2026-12-11 | `watcher` `删除传播` `误删远端` | bisync 刚裁决胜出的 OSS 版本被 watcher 立即删除 | RENAME/MOVE 的旧 key 删除未受 retire_deleted 控制 | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-watcher-death-and-sigterm.md) |
| 2026-12-11 | `rclone` `mtime` `静默回退` | 防乒乓机制整体失效，同步仍「正常」但持续刷新 LastModified | epoch 纳秒写进 mtime 元数据，rclone FloatStringToTime 溢出后静默回退 LastModified | `待验证` | 2026-12-11 | [detail/…](detail/2026-12-11-mtime-epoch-ns-silent-fallback.md) |
| 2026-12-11 | `凭证` `日志泄漏` | AK/SK 可能出现在错误信息、stderr 日志与 workdir 文件名 | remote 用内联连接串构造，rclone 把连接串拼进错误与文件名 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `yaml` `配置不生效` | pull.filter_rules 手工兜底规则从未生效 | yaml tag 写成 `,flow`，实际绑定到 filterrules 字段 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `rclone` `bisync` `永久失败` | max_delete_pct 配 >100 后每轮直接报错，调和完全停摆 | rclone 语义是 0~100 百分比，超限判错且不会自愈 | `待验证` | 2026-12-11 | — |
| 2026-12-11 | `info` `竞态` `数据竞争` | /info 偶发读到撕裂的 pull 状态（同时被调度器写） | 直接 JSON 序列化含 sync.Mutex 的 PullStatus，未持锁拷贝 | `待验证` | 2026-12-11 | — |
