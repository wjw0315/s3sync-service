# 0001 - rclone 以库形态内嵌，产出单二进制

部署验收标准是"只安装一个工具"（两个 Mac + 手机三写入方场景，见 CONTEXT.md）。决定把 `github.com/rclone/rclone` 作为 Go 库 vendor 进本服务，进程内调用 bisync，而不是打包外部 rclone 可执行文件或纯 Go 自研调和逻辑。理由：rclone 从 v1.64 起 bisync 提供可编程入口；S3/OSS 兼容坑（分片 ETag、modtime 元数据）由 rclone 消化；自研等于重造 bisync 的快照比对/删除传播/冲突裁决，正确性风险最高。

## 被否决的选项

- **打包含两个可执行的安装包**：代码改动最小，但二进制版本各自漂移，"一个工具"只算半个达成。
- **纯 Go 自研反向调和**：零新依赖，但要自己实现 bisync 全套机制，否决。

## 后果

- go.mod 膨胀约 300 个模块，与 upstream (mazay/s3sync-service) 的合并从此要靠 cherry-pick。
- rclone 版本必须钉死；bisync 的 Options 结构跨版本会变，升级 = 显式重验。
- 实现第一天先验证 `cmd/bisync` 的导出面与调用稳定性，失败则降级为 exec 外部二进制方案。
