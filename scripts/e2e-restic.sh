#!/usr/bin/env bash
# restic 备份通路 E2E 探针（issue #9 切片⑤，ADR-0006）
# 与 e2e-oss.sh 同口径：无凭据/无 restic → SKIP（exit 0），CI 不变红；人工补跑才算过。
# 用法:
#   S3SYNC_E2E_ENDPOINT=https://oss-cn-hangzhou.aliyuncs.com \
#   S3SYNC_E2E_BUCKET=<专用测试桶> \
#   S3SYNC_E2E_ACCESS_KEY=... S3SYNC_E2E_SECRET_KEY=... \
#   make e2e
# 断言:
#   ① /healthz 200（纯备份站点 sync_mode=none 启动成功，验证切片②none 分支）
#   ② /info BACKUP 块 last_snapshot_id 非空（调度器首轮完成，interval=3s）
#   ③ restic restore 到临时目录后与源目录树一致（快照内容真实可恢复）
#   ④ forget（--tag 保留策略）与 prune 冒烟退出码 0
# 注意: restic 仓库写进同一测试桶的独立前缀（专用一次性桶，无生产污染问题；
#       生产环境的「备份仓库独立桶」约束见 ADR-0006，由配置约定保障）。
set -euo pipefail
cd "$(dirname "$0")/.."

ENDPOINT="${S3SYNC_E2E_ENDPOINT:-}"
BUCKET="${S3SYNC_E2E_BUCKET:-}"
AK="${S3SYNC_E2E_ACCESS_KEY:-}"
SK="${S3SYNC_E2E_SECRET_KEY:-}"
REGION="${S3SYNC_E2E_REGION:-us-east-1}"

if [ -z "$ENDPOINT" ] || [ -z "$BUCKET" ] || [ -z "$AK" ] || [ -z "$SK" ]; then
  echo "SKIP: 需要 S3SYNC_E2E_ENDPOINT/BUCKET/ACCESS_KEY/SECRET_KEY（专用测试桶凭据，禁止用生产桶）"
  exit 0
fi
command -v restic >/dev/null 2>&1 || {
  echo "SKIP: 本机无 restic 二进制（brew install restic 后人工补跑）"
  exit 0
}

TMP="$(mktemp -d /tmp/s3sync-e2e-restic.XXXXXX)"
PREFIX="e2e-restic-$(date +%s)"
LOG="$TMP/service.log"
RESTORE="$TMP/restore"
PASSWORD="e2e-restic-test-password"
SRV_PID=""
cleanup() { [ -n "$SRV_PID" ] && kill "$SRV_PID" 2>/dev/null || true; rm -rf "$TMP"; }
trap cleanup EXIT

# restic 凭据只走 env（与 backup.go backupEnv 同契约）
export RESTIC_REPOSITORY="s3:https://$ENDPOINT/$BUCKET/$PREFIX"
export RESTIC_PASSWORD="$PASSWORD"
export AWS_ACCESS_KEY_ID="$AK"
export AWS_SECRET_ACCESS_KEY="$SK"

echo "[1/5] 构建二进制 + 备份源数据"
CGO_ENABLED=0 go build -o "$TMP/s3sync" .
mkdir -p "$TMP/local/sub"
dd if=/dev/urandom of="$TMP/local/f1.bin" bs=1024 count=1 2>/dev/null
dd if=/dev/urandom of="$TMP/local/sub/f2.bin" bs=1024 count=64 2>/dev/null
echo "restic e2e $(date)" > "$TMP/local/f3.txt"

echo "[2/5] 生成配置（sync_mode=none 纯备份站点，interval=3s 触发首轮）"
cat > "$TMP/config.yml" <<EOF
loglevel: info
sites:
- local_path: $TMP/local
  bucket: $BUCKET
  bucket_path: ignored-by-none-mode
  bucket_region: $REGION
  endpoint: $ENDPOINT
  access_key: $AK
  secret_access_key: $SK
  sync_mode: none
  backup:
    enabled: true
    repo_bucket: $BUCKET
    repo_endpoint: https://$ENDPOINT
    repo_prefix: $PREFIX
    password: $PASSWORD
    interval: 3s
    retention:
      keep_daily: 7
EOF

# 空闲端口起内部 HTTP（固定端口会与本机常驻生产实例冲突，见 docs/bugfix/ 2026-12-12）
HTTP_PORT=$(python3 -c 'import socket
s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')

echo "[3/5] 起服务（纯备份站点）+ /healthz 断言"
"$TMP/s3sync" -config "$TMP/config.yml" -http-port "$HTTP_PORT" -metrics-port 0 > "$LOG" 2>&1 &
SRV_PID=$!
for _ in $(seq 1 50); do
  curl -fsS "http://127.0.0.1:$HTTP_PORT/healthz" >/dev/null 2>&1 && break
  sleep 0.2
done
curl -fsS "http://127.0.0.1:$HTTP_PORT/healthz" >/dev/null || { echo "FAIL: /healthz 不通"; tail -20 "$LOG"; exit 1; }

echo "[4/5] 轮询 /info 等首轮备份（last_snapshot_id 非空，超时 60s）"
SID=""
for _ in $(seq 1 120); do
  SID=$(curl -fsS "http://127.0.0.1:$HTTP_PORT/info" 2>/dev/null \
    | python3 -c 'import json,sys; d=json.load(sys.stdin); b=d.get("BACKUP") or {}; s=list(b.values())[0] if b else {}; print(s.get("last_snapshot_id") or "")' 2>/dev/null || true)
  [ -n "$SID" ] && break
  sleep 0.5
done
[ -n "$SID" ] || { echo "FAIL: 60s 内未见 last_snapshot_id"; tail -20 "$LOG"; exit 1; }
echo "  snapshot_id=$SID"

echo "[5/5] restore 比对 + forget/prune 冒烟"
kill "$SRV_PID" 2>/dev/null || true
wait "$SRV_PID" 2>/dev/null || true
SRV_PID=""

restic restore "$SID" --target "$RESTORE" >/dev/null || { echo "FAIL: restic restore 退出非 0"; exit 1; }
# restic restore 产物路径形如 <target>/<snapshot_id>/<local 内容>
SNAPDIR=$(find "$RESTORE" -mindepth 1 -maxdepth 1 -type d | head -1)
diff -r "$TMP/local" "$SNAPDIR" >/dev/null || { echo "FAIL: 恢复内容与源目录不一致"; diff -r "$TMP/local" "$SNAPDIR" | head -10; exit 1; }

# forget/prune 冒烟：按仓库全部快照走保留策略（服务侧 tag 语义已由单测锁住）
restic forget --keep-daily 7 >/dev/null || { echo "FAIL: restic forget 退出非 0"; exit 1; }
restic prune >/dev/null || { echo "FAIL: restic prune 退出非 0"; exit 1; }

echo "E2E PASS: 纯备份站点健康 ✅ 首轮快照 ✅ restore 一致 ✅ forget/prune ✅（前缀 $PREFIX 留在测试桶，可定期清理）"
