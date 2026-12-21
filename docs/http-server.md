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

# HTTP server

The HTTP server is started by default and listens for port `8090`, which can be changed via [the command line arguments](configuration.md#command-line-args).

| Resource | Response code | Description |
|----------|:-------------:|-------------|
| `/` | `200` | Web console (embedded single-page app, OWN-5): per-site sync/backup status with manual trigger buttons. Data source is `GET /api/sites`, polled every 5 seconds. |
| `/reload` | `200` | Triggers [application reload](how-it-works.md#application-reload), there is an optional URL parameter - `force` |
| `/info` | `200` | Returns some basic info on the application, such as running version, startup time, etc. |
| `/healthz` | `200` | Same as `/info` but excluded from the logs. Used for k8s health checks. |
| `/api/sites` | `200` | Sanitized per-site configuration view (OWN-5): name, sync mode, bucket, local path, retention — plus push/pull/backup status snapshots. Never contains access keys, secret keys or backup passwords. |
| `/api/sites/{name}/push` | `202`/`409` | Manually trigger one push round (re-scan local files and upload). `409` if a round is already running. |
| `/api/sites/{name}/pull` | `202`/`409` | Manually trigger one bisync reconciliation round (mutually exclusive with the scheduled round). `404` if pull is not enabled, `409` if busy. |
| `/api/sites/{name}/backup` | `202`/`409` | Manually trigger one backup cycle (snapshot + retention cleanup). `404` if backup is not enabled, `409` if busy. |

### Web console

The console at `/` is a single embedded HTML file (no external assets, works offline).
It renders one card per site: mode badges, a circuit view of the active channels
(push / bisync reconciliation / backup), non-sensitive facts, and manual trigger buttons
with a confirmation dialog stating that OSS request costs apply. Trigger results are
resolved by watching the channel's `Running` flag across polls; a `409` shows a busy
toast. If polling fails, the page keeps the last known state and shows a reconnect
banner. It follows the system light/dark color scheme.

