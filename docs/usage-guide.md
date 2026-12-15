# 使用文档（场景化）

按场景说明怎么配、怎么跑、怎么验证，以及备份出事后怎么恢复。
完整字段表见 [configuration.md](configuration.md)，恢复 SOP 细节见 [backup-restore-sop.md](backup-restore-sop.md)。

## 场景选型

一个站点（site）= 一对「本地目录 ↔ 对象存储桶/前缀」，用 `sync_mode` 和 `backup.enabled` 决定能力：

| 需求 | sync_mode | pull.enabled | backup.enabled | 行为 |
|---|---|---|---|---|
| 本地改动实时上传到 OSS | `push`（默认） | 否 | 否 | 启动全量对账 + watcher 实时上传；永不删远端（除非 `retire_deleted: true`） |
| 多台设备收敛、OSS→本地、删除传播 | `bisync` | 是 | 否 | 正向实时上传 + 每 `interval` 一轮 rclone bisync 双向调和 |
| 只做定时快照备份，不走同步 | `none` | 否 | 是 | 只起 restic 备份调度器 |
| 同步 + 备份叠加 | `push` 或 `bisync` | 按需 | 是 | 两套通路同进程独立调度、独立状态 |

> `sync_mode` 未配置时按 `pull.enabled` 推导：`true` → `bisync`，否则 `push`。显式 `sync_mode` 优先，和 `pull.enabled` 冲突时以 `sync_mode` 为准并打告警。

前置要求（通用）：

- `local_path` 必须是**绝对路径**且目录已存在。
- 对象存储凭据优先级：站点级 `access_key/secret_access_key` > 全局配置 > 环境变量/IAM 角色；`bucket_region` 同理（全局是 `aws_region`）。
- 站点内软链接会被忽略。
- S3 兼容存储（阿里云 OSS、Backblaze 等）在站点加 `endpoint`，见 [s3-compatible.md](s3-compatible.md)。

## 1. 实时同步场景（push）

### 配置

```yaml
loglevel: info
upload_workers: 10
checksum_workers: 5
watch_interval: 30s
s3_ops_retries: 3

sites:
  - name: my-data
    local_path: /abs/path/to/data
    bucket: my-sync-bucket
    bucket_path: data
    endpoint: https://oss-cn-hangzhou.aliyuncs.com   # 非 AWS 时必填
    bucket_region: cn-hangzhou
    storage_class: STANDARD
    sync_mode: push
    retire_deleted: false        # 默认 false：本地删除不删远端，推荐
    exclusions:
      - .[Dd][Ss]_[Ss]tore
      - "\\..*\\.swp$"
    inclusions:
      - ".*"                     # 默认全包含；exclusions 优先级更高
    access_key: <AK>
    secret_access_key: <SK>
```

### 启动

二进制：

```bash
./s3sync-service -config /path/to/config.yml
```

Docker：

```bash
docker run --rm -d --name s3sync-service \
  -v /path/to/config.yml:/app/config.yml:ro \
  -v /abs/path/to/data:/abs/path/to/data:ro \
  -p 8090:8090 -p 9350:9350 \
  ghcr.io/mazay/s3sync-service:master \
  ./s3sync-service -config /app/config.yml
```

### 启动后行为与验证

1. 启动先做一次全量对账（本地走树 vs 桶内 listing，按 ETag/checksum 比对，本地有远端无的上传）。
2. 随后 watcher 按 `watch_interval` 持续监听，本地新增/修改会触发上传；比对内容一致的跳过 PUT。
3. 验证：
   - 日志出现 `finished initial sync for site ...`，之后改动本地文件出现 `successfully uploaded file: <bucket>/<key>`。
   - `curl http://127.0.0.1:8090/healthz` 返回 200。
   - `curl http://127.0.0.1:8090/info` 看 `STATUS`、`SITES`。

常用参数：

```bash
-config /path/to/config.yml   # 配置文件（默认 config.yml）
-http-port 8090               # /info /healthz /reload 端口，0 关闭
-metrics-port 9350            # Prometheus 端口，0 关闭
-metrics-path /metrics
-pprof-port 0                 # 仅 loopback 的 pprof 诊断端口，默认关闭
```

### 注意

- 正向通路（watcher/上传）改配置后 `curl http://127.0.0.1:8090/reload` 即可生效；`reload` 只能调高日志级别，不能调低。
- `retire_deleted: true` 会让本地删除传播到远端——误删风险高；接入 bisync 后应保持 `false`，删除交给 bisync。

## 2. 双向同步场景（bisync）

适用：多台机器/手机共享同一桶、需要把 OSS 新对象拉回本地、需要传播删除。

### 配置（在 push 站点基础上叠加）

```yaml
sites:
  - name: vault
    local_path: /abs/path/to/vault
    bucket: my-sync-bucket
    bucket_path: vault
    endpoint: https://oss-cn-hangzhou.aliyuncs.com
    sync_mode: bisync
    retire_deleted: false          # 删除只归 bisync 管，push 侧不删
    pull:
      enabled: true
      interval: 30m
      offset: 0                    # 多台机器错峰：如 Pro 0、Air 15m
      resync: false                # 仅首次初始化/改过滤规则/切换 usmt 档位时临时 true
      dry_run: false               # true 只输出差异不动数据
      max_delete_pct: 50           # 单轮删除占比上限（百分比），超限中止本轮
      workdir: ~/.local/state/s3sync-service/bisync/vault   # 必须在 local_path 之外
      # use_server_mod_time: true  # 默认 true（省每对象 1 次 HEAD）；显式 false 为保守档
```

### 首次启用流程

1. 确认 `local_path` 存在且为绝对路径；建议先在 OSS 桶开启版本控制（误删可翻历史版本恢复）。
2. 先设 `pull.dry_run: true` 启动，看日志/差异报告确认方向无误。
3. 设 `pull.resync: true`、`dry_run: false`，启动跑一轮 `--resync` 建立基线（单侧独有文件双向补齐，两侧都有则新者胜）。
4. 看 `curl http://127.0.0.1:8090/info` 的 `PULL.<站点名>`：`last_error` 为空、`last_run` 已更新。
5. 把 `resync` 改回 `false`，**重启服务**，之后按 `interval` 网格调度。

### 冲突与安全机制

- 冲突裁决 newer wins：赢家覆盖，输家改名为带 `.conflictN` 后缀的副本留在本地，人工合并处理。
- 每轮删除超过 `max_delete_pct` 会中止本轮。
- 锁文件（`workdir/.lck`）2 小时过期，进程被 kill 不会永久卡死。
- 超时轮导致基线缺失时，服务会自动用一次 `--resync` 兜底重建基线；`last_error` 会写明拒绝兜底的原因。
- 过滤规则由 `exclusions`/`inclusions` 自动转成 rclone glob；译不动时用 `pull.filter_rules` 手写（`- pattern` 排除）。

### 验证与注意

- `/info` 的 `PULL` 字段：`running` / `last_run` / `last_duration` / `last_error` / `next_run`。
- 改了 `pull` 下任何配置（凭据、过滤、interval、offset、usmt 档位）都必须**重启服务**，`/reload` 不重启 pull 调度器。
- 改了过滤规则、或切换 `use_server_mod_time` 档位后，旧快照失效：设 `resync: true` 跑一轮，再关掉重启。
- `workdir` 绝不能放在 `local_path` 里面，否则会被正向通路当数据上传。

## 3. 备份场景（restic 快照）

实时同步不是备份：删除会传播、坏状态秒级扩散、无历史可回退。需要可回滚的历史版本时开 `backup` 块。备份仓库放在**独立桶/前缀**，与同步镜像物理隔离。

### 前置

- 宿主机安装 `restic`（≥ 0.16，或配置 `restic_path`）。
- 准备独立备份桶（`repo_bucket`）与端点（`repo_endpoint`）。
- `backup.password` 仓库密码：**丢失密码 = 仓库数据全部不可恢复**，离线另存一份。
- 备份桶复用站点级 AK/SK（`access_key`/`secret_access_key`）。

### 配置 A：纯备份站点（不同步）

```yaml
sites:
  - name: vault-backup
    local_path: /abs/path/to/vault
    sync_mode: none
    access_key: <AK>
    secret_access_key: <SK>
    backup:
      enabled: true
      repo_bucket: my-restic-bucket
      repo_endpoint: https://oss-cn-hangzhou.aliyuncs.com
      repo_prefix: vault
      password: <repo-password>
      interval: 24h
      offset: 0
      retention:
        keep_daily: 7
        keep_weekly: 4
        keep_monthly: 0
      prune_interval: 168h
      check_interval: 168h
      restic_path: restic
```

### 配置 B：同步 + 备份叠加

保留 `sync_mode: push` 或 `bisync`，在同一个 site 下追加 `backup:` 块即可（`sync_mode` 不能是 `none` 时同理保留原值）。

### 启动后行为

1. 启动校验 `restic` 二进制；缺失只在启动日志报错并禁用该站点备份，不影响其他站点。
2. 必填校验 fail fast：`enabled: true` 时缺 `repo_bucket`/`repo_endpoint`/`password` 或 `local_path` 非绝对路径，直接启动失败。
3. 每轮：`restic snapshots` 探测仓库 → 不存在则 `init` → `backup --tag <站点名>` → 写恢复映射资料 → `forget` 按保留策略清理（`keep_*` 全 0 则跳过）。
4. `prune` / `check` 各自按 `prune_interval` / `check_interval` 到期在同一轮串行补跑（默认 168h）。
5. 每轮成功备份后，服务会在备份桶根目录写一份恢复映射资料 `s3sync-backup-meta/<站点名>.json`（站点名里的 `/`、`:` 替换为 `_`）。内容含 `site_name`、`local_path`、`restic_repository`、`repo_endpoint`、`repo_bucket`、`repo_prefix`、`exclusions`、`updated_at` 与恢复提示；**不含仓库密码和 AK/SK**。写失败只告警，不影响已完成的快照，下轮重试。
6. 轮预算 `interval - 1m`（不足 5 分钟按 5 分钟）；同站点单飞，上轮未完成跳过本轮。

### 验证

```bash
curl -s http://127.0.0.1:8090/info | jq '.BACKUP'
```

看 `BACKUP.<站点名>` 的 `last_success`、`last_snapshot_id`、`last_error`、`next_run`、`running`、`last_duration`。
Prometheus：`s3sync_backup_last_success_timestamp`（按 site 分面，告警建议 now - 值 > 2×interval）、`s3sync_errors_count{scope="backup"}` 递增、`s3sync_watchdog_*` 见 [prometheus-exporter.md](prometheus-exporter.md)。

### 注意

- 改 `backup` 下任何配置（interval/repo/retention 等）都必须**重启服务**，`/reload` 不重启备份调度器。
- 站点 `exclusions` 会复用到 restic；译不成 glob 的规则只告警并继续备份（宁多勿漏）。

## 4. 备份恢复场景

恢复全部用 `restic` CLI 直接执行，不依赖 s3sync-service 进程在跑。

### 4.1 准备三样东西

都在站点 `backup` 配置里：

- 仓库地址：`s3:https://<repo_endpoint 的 host>/<repo_bucket>[/<repo_prefix>]`
- 仓库密码：`backup.password`
- 对象存储 AK/SK：站点级 `access_key`/`secret_access_key`

**忘记站点名/本地路径时**，直接看备份桶里的映射资料（每轮备份成功自动写入）：

```bash
# 列出备份桶里所有站点的映射资料
aws --endpoint-url https://<endpoint-host> s3 ls s3://<repo_bucket>/s3sync-backup-meta/
# 读取某个站点的映射资料
aws --endpoint-url https://<endpoint-host> s3 cp s3://<repo_bucket>/s3sync-backup-meta/<站点名归一后的文件名>.json -
```

资料里的 `site_name` 就是 restic 快照 tag，`local_path` 是原同步目录，`restic_repository` 是仓库地址。
密码与 AK/SK 不在资料里（离线另存）。

### 4.2 恢复步骤

1. 设置环境变量（凭据只走 env，不写命令行）：

   ```bash
   export RESTIC_REPOSITORY="s3:https://<endpoint-host>/<repo_bucket>[/<repo_prefix>]"
   export RESTIC_PASSWORD="<backup.password>"
   export AWS_ACCESS_KEY_ID="<AK>"
   export AWS_SECRET_ACCESS_KEY="<SK>"
   ```

2. 列快照，按时间和 tag（tag = 站点 `name`）挑选恢复点：

   ```bash
   restic snapshots --tag <站点名>
   ```

   站点名来自配置里该站点的 `name`；没写 `name` 时服务自动派生为 `<bucket>/<bucket_path>`（如 `my-bucket/vault`）。不确定 tag 时可先不带 `--tag` 执行 `restic snapshots` 列出全部快照。也可以直接从 `/info` 的 `BACKUP.<站点名>.last_snapshot_id` 拿最近成功快照 ID。

3. **先恢复到临时目录，绝不直接覆盖现役目录**：

   ```bash
   restic restore <snapshot_id> --target /tmp/restore-<date>
   # 产物路径形如 /tmp/restore-<date>/<snapshot_id>/<local_path 内容>
   ```

   只恢复个别文件时加 `--include <路径>`（如 `--include /abs/path/to/file`）。

4. 人工核对临时目录内容，确认是想要的版本。

5. 停掉相关同步服务（避免恢复过程中被 watcher/bisync 再次改动），把核对过的数据拷回目标目录，再启动服务。

6. 全库校验（建议在恢复演练时做）：

   ```bash
   restic check --read-data
   ```

### 4.3 全量重建到新机器

新机器装好 `restic`，重复 4.2 的 1→3 步把最新快照恢复到目标目录，然后按第 1/2 节配置启动 s3sync-service 即可。

### 4.4 恢复前的健康排查

先看 `/info` 的 `BACKUP.<站点名>`：

| 字段 | 解读 |
|---|---|
| `running` | 备份轮进行中 |
| `last_success` | 最近一次成功轮时间；长时间停在旧值 = 备份断了 |
| `last_snapshot_id` | 最近成功快照 ID（恢复入口） |
| `last_error` | 非空即上轮失败原因 |
| `next_run` | 下一轮调度时刻 |

常见问题：

- `restic 二进制不可用`：宿主机没装 restic 或 `restic_path` 配错。修好后**重启服务**。
- 仓库锁残留（进程被 SIGKILL 过）：确认无活跃备份轮后执行 `restic unlock`。
- `forget` 失败不会让整轮失败，下轮重试；`prune`/`check` 失败同样下轮重试。
- 手动调整保留策略：改 `backup.retention` 重启；或同 env 下直接 `restic forget --tag <站点名> --keep-daily 7 ...`，清理空间再单独跑 `restic prune`。

### 4.5 没有开 backup 时能怎么救

只有同步镜像（没有 restic 快照）时，恢复能力取决于桶是否开了版本控制：OSS 历史版本可找回被覆盖/删除的对象；否则 bisync 传播的删除无法回退。这也是同步场景建议单独开 `backup` 的原因。

## 5. 通用运维操作

### 健康与状态

```bash
curl -s http://127.0.0.1:8090/healthz                 # 200 即进程存活
curl -s http://127.0.0.1:8090/info                    # 状态总览（含 PULL / BACKUP 块）
curl -s http://127.0.0.1:9350/metrics | grep s3sync   # Prometheus 指标
```

`/info` 顶层字段：`VERSION`、`STARTUPTIME`、`STATUS`、`SITES`、`UPLOADWORKERS`、`CHECKSUMWORKERS`、`LOGLEVEL`、`PULL`、`BACKUP`。

### 配置生效方式

| 配置 | 生效方式 |
|---|---|
| 正向通路（push：exclusions/workers/watch_interval 等） | `/reload` 或重启；`/reload` 需配置有实际变化，`/reload?force` 强制 |
| `pull`（bisync）整块 | **必须重启服务** |
| `backup`（restic）整块 | **必须重启服务** |
| 日志级别 | `/reload` 只能调高，不能调低 |
| 命令行参数（端口、config 路径、configmap） | 重启（改启动参数） |

### 内存护栏（默认开启）

`memory_watchdog` 默认在每轮调度结束后的轮间检查 live heap：超过 `max_heap_mb`（默认 1024）或连续 `consecutive_rounds`（默认 4）轮每轮增长 ≥ `min_growth_mb`（默认 1MB）时记录日志并自愈退出，由 launchd KeepAlive / k8s 拉起。不会打断进行中的轮。可整段省略用默认值，禁止时写 `enabled: false`。

### 日志排查

- 上传成功/失败：`successfully uploaded file` / `failed to upload object`。
- bisync 失败原因看日志 `rclone:` 前缀行，以及 `/info` 的 `PULL.*.last_error`。
- 备份失败原因看 `/info` 的 `BACKUP.*.last_error`（restic stderr 尾行）。
