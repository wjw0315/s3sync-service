# 备份恢复 SOP（restic 直调通路）

适用：issue #9 备份能力（ADR-0006）产生的快照恢复。恢复操作全部用 restic CLI 直接执行，不依赖 s3sync-service 进程。

## 前提

- 本机装 restic（`brew install restic` / apt 同名包），版本 ≥ 0.16。
- 拿到三样东西（都在 s3sync 配置的站点 `backup` 块里）：
  - 仓库地址：`s3:https://<repo_endpoint>/<repo_bucket>/<repo_prefix>`
  - 仓库密码：`backup.password`（**密码丢失 = 仓库数据全部不可恢复**，离线另存一份）
  - 对象存储 AK/SK：站点级 `access_key`/`secret_access_key`（或全局默认）

## 恢复步骤

1. 设置环境变量（凭据只走 env，不进命令行）：

   ```bash
   export RESTIC_REPOSITORY="s3:https://<endpoint>/<repo_bucket>/<repo_prefix>"
   export RESTIC_PASSWORD="<backup.password>"
   export AWS_ACCESS_KEY_ID="<AK>"
   export AWS_SECRET_ACCESS_KEY="<SK>"
   ```

2. 列快照，按 `time` 和 `tags`（tag = 站点名）选恢复点：

   ```bash
   restic snapshots --tag <站点名>
   ```

   忘记站点名时：先看备份桶里的映射资料 `s3sync-backup-meta/<站点名归一后>.json`
   （每轮成功备份自动写入，含 `site_name`/`local_path`/`restic_repository`，不含密码与 AK/SK）：

   ```bash
   aws --endpoint-url https://<endpoint-host> s3 ls s3://<repo_bucket>/s3sync-backup-meta/
   ```

   或不带 `--tag` 执行 `restic snapshots`，从 `Paths`/`Tags` 列反查。

3. 恢复到**临时目录**（绝不直接覆盖现役目录）：

   ```bash
   restic restore <snapshot_id> --target /tmp/restore-<date>
   # 产物路径形如 /tmp/restore-<date>/<snapshot_id>/<local_path 内容>
   ```

4. 人工核对临时目录内容（确认是要的版本），再拷回目标目录。

5. 全库校验（可选但建议，恢复演练时做）：

   ```bash
   restic check --read-data
   ```

## 健康排查（先看服务再动手）

`GET /info` 的 `BACKUP.<站点名>` 块：

| 字段 | 解读 |
|---|---|
| `running` | 备份轮进行中 |
| `last_success` | 最近一次成功轮的时间；长时间停在旧值 = 备份断了 |
| `last_snapshot_id` | 最近成功快照；恢复入口 |
| `last_error` | 非空即上轮失败原因（`restic <op> 失败: ...: stderr 尾行`） |
| `next_run` | 下一轮调度时刻 |

Prometheus：`s3sync_backup_last_success_timestamp`（按 site 分面，告警建议：now - 值 > 2×interval）；`s3sync_errors_count{scope="backup"}` 递增。

常见失败：

- `restic 二进制不可用`：宿主机没装 restic 或 `restic_path` 配错。装好/改好后**重启服务**（reload 不会重启备份调度器，与 pull 同病，见 ADR-0006）。
- 仓库锁残留（SIGKILL 过进程）：`restic unlock`（确认无活跃备份轮后）。
- 改了 backup 配置（interval/repo/retention）：需重启服务生效。

## 保留策略调整

改站点 `backup.retention`（`keep_daily/weekly/monthly`），重启服务。下轮 forget 生效。手动立即清理：`restic forget --tag <站点名> --keep-daily 7 ...`（同 env 下执行）。prune 单独跑：`restic prune`（默认 168h 自动一轮）。
