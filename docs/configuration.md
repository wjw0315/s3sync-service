<!--
s3sync-service - Realtime S3 synchronisation tool
Copyright (c) 2020  Yevgeniy Valeyev

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <http://www.gnu.org/licenses/>.
 -->

# Command line args

```bash
Usage of ./s3sync-service:
  -config string
    	Path to the config.yml (default "config.yml")
  -configmap string
    	K8s configmap in the format namespace/configmap, if set config is ignored and s3sync-service will read and watch for changes in the specified configmap
  -http-port string
    	Port for internal HTTP server, 0 to disable (default "8090")
  -metrics-path string
    	Prometheus exporter path (default "/metrics")
  -metrics-port string
    	Prometheus exporter port, 0 to disable the exporter (default "9350")
  -pprof-port int
    	net/http/pprof port bound to 127.0.0.1 only, 0 to disable (default 0)
```

`-pprof-port` 仅供内存/CPU 泄漏诊断用（issue #11）：开启后 `curl http://127.0.0.1:<port>/debug/pprof/heap -o heap.prof` 抓 heap profile。它只绑定 loopback；http-port/metrics-port 使用独立 mux，不暴露 pprof。默认关闭，LaunchAgent/部署模板按需开启。

# Example configuration

```yaml
access_key: AKIAI44QH8DHBEXAMPLE
secret_access_key: je7MtGbClwBF/2Zp9Utk/h3yCo8nvbEXAMPLEKEY
aws_region: us-east-1
loglevel: info
upload_workers: 5
checksum_workers: 5
watch_interval: 30s
s3_ops_retries: 3
# 内存护栏（默认开启，以下为默认值，可整段省略）
memory_watchdog:
  enabled: true
  max_heap_mb: 1024
  consecutive_rounds: 4
  min_growth_mb: 1
sites:
- name: my-precious-data
  local_path: /some/local/path
  bucket: my-s3-backups
  bucket_path: precious-data
  storage_class: STANDARD_IA
  retire_deleted: true
  exclusions:
  - .[Dd][Ss]_[Ss]tore
# Another site, uses the same S3 bucket but different bucket_path and STANDARD storage_class
- local_path: /some/other/local/path
  bucket: my-s3-backups
  bucket_path: less-precious-data
  exclusions:
  - .[Dd][Ss]_[Ss]tore
  - .[Aa]pple[Dd]ouble
  - "[Tt]humbs.db"
# Third site, uses different S3 bucket, region, dedicated access key
# and overrides global watch_interval and s3_ops_retries
- local_path: /some/other/local/path
  bucket: my-synced-data
  bucket_region: eu-central-1
  access_key: BKIAI44QH8DHBEXAMPLE
  secret_access_key: fe7MtGbClwBF/2Zp9Utk/h3yCo8nvbEXAMPLEKEY
  retire_deleted: true
  watch_interval: 1s
  s3_ops_retries: 10
  exclusions:
  - logs
  inclusions:
  - "subpath/*"
```

# Global configuration options

| Variable | Description | Default | Required |
|----------|-------------|---------|----------|
| access_key | Global AWS Access Key | n/a | no |
| secret_access_key | Global AWS Secret Access Key | n/a | no |
| aws_region | [AWS region](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/using-regions-availability-zones.html#concepts-available-regions) | n/a | no |
| loglevel | Logging level, valid options are - `trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic`. With log level set to `trace` logger will output everything, with `debug` everything apart from `trace` and so on. | `info` | no |
| upload_queue_buffer | Number of elements in the upload queue waiting for processing, might improve performance, however, increases memory usage | `0` | no |
| checksum_workers | Number of checksum workers for the service | `2 in k8s, otherwise <CPU cores> * 2` | no |
| upload_workers | Number of upload workers for the service | `10` | no |
| watch_interval | Interval for file system watcher in format of number and a unit suffix. Valid time units are "ns", "us" (or "µs"), "ms", "s", "m", "h". | `1000ms` | no |
| s3_ops_retries | Number of retries for upload and delete operations | `5` | no |
| memory_watchdog.enabled | 内存护栏开关（三态：不写=开启，写 `false` 才关闭）。轮末检查 live heap，超 `max_heap_mb` 或连续 `consecutive_rounds` 轮每轮增长 ≥ `min_growth_mb` 时记日志并自愈退出，交 launchd KeepAlive / k8s 拉起。检查只发生在 bisync 轮结束后的轮间窗口，绝不打断进行中的轮。 | `true` | no |
| memory_watchdog.max_heap_mb | live heap 绝对上限（MB），轮末强制 GC 后采样。默认对 16GB 机器安全（常态轮后 live ~100MB，10 倍余量）。 | `1024` | no |
| memory_watchdog.consecutive_rounds | 触发自愈所需的连续增长轮数。 | `4` | no |
| memory_watchdog.min_growth_mb | 计入「增长」的单轮最小增量（MB），低于此不计——vault 自然增长（KB 级/轮）不会累积误判。 | `1` | no |

配套指标（metrics-port）：`s3sync_watchdog_heap_alloc_bytes{site}` 轮末 live heap、`s3sync_watchdog_restarts_total{site}` 自愈触发计数。

---

# Site configuration options

| Variable | Description | Default | Required |
|----------|-------------|---------|----------|
| name | Human friendly site name | `bucket/bucket_path` | no |
| local_path | **Absolute** path on local file system to be synced with S3 | n/a | yes |
| endpoint | An optional endpoint URL (hostname only or fully qualified URI) that overrides the default generated endpoint for a client. May also become handy when using S3 compatible storage providers. | n/a | no |
| bucket | S3 bucket name | n/a | yes |
| bucket_path | S3 path prefix | n/a | no |
| bucket_region | [S3 bucket region](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/using-regions-availability-zones.html#concepts-available-regions) | `global.aws_region` | no |
| retire_deleted | Remove files from S3 which do not exist locally | `false` | no |
| storage_class | [S3 storage class](https://docs.aws.amazon.com/AmazonS3/latest/dev/storage-class-intro.html#sc-compare) | `STANDARD` | no |
| access_key | Site AWS Access Key | `global.access_key` | no |
| secret_access_key | Site AWS Secret Access Key | `global.secret_access_key` | no |
| watch_interval | Interval for file system watcher in format of number and a unit suffix. Valid time units are "ns", "us" (or "µs"), "ms", "s", "m", "h". | `global.watch_interval` | no |
| exclusions | List of regex filters for exclusions, please consult with [Go regex syntax](https://github.com/google/re2/wiki/Syntax) for more details | n/a | no |
| inclusions | List of regex filters for inclusions, please consult with [Go regex syntax](https://github.com/google/re2/wiki/Syntax) for more details, **`exclusions` have higher priority.** | `[".*"]` | no |
| s3_ops_retries | Number of retries for upload and delete operations | `global.s3_ops_retries` | no |
| sync_mode | Site capability: `push` (watcher realtime upload only, default), `bisync` (push + reverse path), or `none` (no sync — pairs with a `backup`-only site). Unset falls back to `pull.enabled` (`bisync`) / `push` | derived from `pull.enabled` | no |
| pull | Reverse path (OSS → local) reconciliation, see below | disabled | no |
| backup | restic snapshot backup path, see below | disabled | no |

---

# Pull (reverse path) options

The optional `pull` block on a site runs `rclone bisync` on a fixed schedule to reconcile
the bucket back into `local_path` (downloads, renames and deletion propagation). Requires an
**absolute** `local_path` that already exists. Site credentials and `bucket`/`bucket_path`
are reused; they are passed to rclone through environment variables, so nothing secret is
written to disk or into logs. Deletions removed on the bucket are reflected locally and vice
versa; `retire_deleted` stays `false` (deletion is owned by bisync, not the push path).

```yaml
sites:
  - name: JiaweiWu
    local_path: /Users/you/vault
    bucket: my-bucket
    bucket_path: vault
    pull:
      enabled: true
      interval: 30m
      offset: 0
      workdir: ~/.local/state/s3sync-service/bisync/JiaweiWu
```

| Variable | Description | Default | Required |
|----------|-------------|---------|----------|
| enabled | Enable the reverse path for this site | `false` | no |
| interval | Reconciliation period (Go duration, e.g. `30m`) | `30m` | no |
| offset | Phase offset inside the interval, used to stagger two machines off the same bucket (Pro `0`, Air `15m`) | `0` | no |
| resync | Run one full `bisync --resync` round to (re)build the snapshot baseline, then disable it again | `false` | no |
| dry_run | Pass `--dry-run` through to rclone: report the diff, change nothing | `false` | no |
| max_delete_pct | Maximum percentage of files a single round may delete before aborting (rclone semantics — a **percentage**, `0`–`100`; values above 100 are clamped to 50 with a warning) | `50` | no |
| workdir | bisync snapshot and lock directory. **Must live outside the synced tree** or the push path will upload it | `~/.local/state/s3sync-service/bisync/<site>` | no |
| filter_rules | Manual rclone filter lines used verbatim (first match wins, `- pattern` excludes). Use as a fallback when your `exclusions`/`inclusions` regex cannot be translated to globs | derived from `exclusions`/`inclusions` | no |

Notes:

- `exclusions`/`inclusions` are translated to rclone glob rules; regex constructs that have no
  safe glob equivalent (`*+(){}|^?\` or unbalanced brackets) are dropped with a warning. Any
  untranslatable inclusion disables the whole inclusion group and falls back to exclusions-only.
- Changing the translated filter set invalidates the bisync snapshot: set `resync: true`, run one
  round, then turn it off and restart the service to apply.
- The scheduler captures the site config at load time. After `/reload`, the pull settings
  (credentials, filters, interval, offset) keep their old values — restart the service to change them.
- A stale bisync lock expires after 2 hours, so a crash cannot wedge the schedule forever.
- A round interrupted by its timeout can leave the bisync snapshot unusable; the next round then
  fails immediately with `cannot find prior Path1 or Path2 listings`. The service detects that and
  re-runs the round once with `--resync` to rebuild the baseline automatically (the round's
  `last_error` says when it decided not to, e.g. the timeout already consumed the whole budget).

---

---

# Backup (restic) options

The optional `backup` block snapshots `local_path` into a restic repository on every schedule
tick using the `restic` binary as a child process (ADR-0006). The repository lives in its own
bucket/prefix, physically separate from the sync mirror. The repo password and object-storage
credentials are passed through child-process environment variables only — never on the argv.
Site `exclusions` are reused: untranslatable regexes are kept with a warning (backup errs on
the side of including more, the opposite of the pull path). Status is exposed at `/info` under
`BACKUP`; see the [restore SOP](backup-restore-sop.md) for recovery.

```yaml
sites:
  - name: JiaweiWu
    local_path: /Users/you/vault
    sync_mode: none          # backup-only site
    backup:
      enabled: true
      repo_bucket: my-restic-bucket
      repo_endpoint: https://oss-cn-hangzhou.aliyuncs.com
      repo_prefix: vault
      password: keep-this-offline-too
      interval: 24h
      retention:
        keep_daily: 7
        keep_weekly: 4
```

| Variable | Description | Default | Required |
|----------|-------------|---------|----------|
| enabled | Enable restic backups for this site | `false` | no |
| repo_bucket | Bucket holding the restic repository — use a bucket separate from the sync bucket | n/a | yes |
| repo_endpoint | Object storage endpoint for the repo bucket | n/a | yes |
| repo_prefix | Prefix inside the repo bucket | repo root | no |
| password | restic repository password. **Lost password = unrecoverable repository**; keep an offline copy | n/a | yes |
| interval | Backup cycle period (Go duration) | `24h` | no |
| offset | Phase offset on the interval grid for staggering | `0` | no |
| retention | `keep_daily`/`keep_weekly`/`keep_monthly` passed to `restic forget`; all zero disables forget | all `0` | no |
| prune_interval | `restic prune` maintenance period | `168h` | no |
| check_interval | `restic check` maintenance period | `168h` | no |
| restic_path | restic binary (PATH name or absolute path); validated at startup — a missing binary disables only this site's backups | `restic` | no |

Notes:

- The repository is created automatically on the first cycle (`init` is idempotent, probed via
  `restic snapshots`).
- `forget` never runs `--prune`; prune and check run on their own periods, serialised after a
  successful backup cycle.
- Changing any `backup` value requires a service restart: like the pull path, the scheduler
  captures the site struct at startup and `/reload` does not restart it.
- After each successful backup cycle the service writes a restore mapping object to the repo
  bucket at `s3sync-backup-meta/<site>.json` (`site_name`, `local_path`, `restic_repository`,
  etc.; never the password or AK/SK), so a restore does not depend on remembering the site
  name. `/` and `:` in the site name are replaced with `_` in the key.
