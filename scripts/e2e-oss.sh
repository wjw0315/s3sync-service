#!/usr/bin/env bash
# 真桶 E2E 探针（约束门禁：单测全绿 ≠ 桶行为正确，ETag 大小写 bug 曾单测全绿但线上无限重传）
# 用法:
#   S3SYNC_E2E_ENDPOINT=https://oss-cn-hangzhou.aliyuncs.com \
#   S3SYNC_E2E_BUCKET=<专用测试桶> \
#   S3SYNC_E2E_ACCESS_KEY=... S3SYNC_E2E_SECRET_KEY=... \
#   make e2e
# 任一变量缺失 → SKIP（exit 0），CI 不因此变红。
# 断言:
#   ① /healthz 200（配置+站点启动成功）
#   ② 3 个新文件被上传（服务日志出现对象 key）
#   ③ 静置一个扫描周期后零新增 "checksums missmatch"（ETag 循环重传哨兵，见 docs/bugfix/ 2026-12-11 两条）
# 未覆盖: 删除传播断言（需远端列举能力，待补 rclone/aws CLI 后加）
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

TMP="$(mktemp -d /tmp/s3sync-e2e.XXXXXX)"
PREFIX="e2e-$(date +%s)"
LOG="$TMP/service.log"
SRV_PID=""
cleanup() { [ -n "$SRV_PID" ] && kill "$SRV_PID" 2>/dev/null || true; rm -rf "$TMP"; }
trap cleanup EXIT

echo "[1/4] 构建二进制"
CGO_ENABLED=0 go build -o "$TMP/s3sync" .

echo "[2/4] 生成配置（bucket_path=$PREFIX，只写测试桶独立前缀）"
mkdir -p "$TMP/local"
cat > "$TMP/config.yml" <<EOF
loglevel: info
sites:
- local_path: $TMP/local
  bucket: $BUCKET
  bucket_path: $PREFIX
  bucket_region: $REGION
  endpoint: $ENDPOINT
  access_key: $AK
  secret_access_key: $SK
EOF

# 空闲端口起内部 HTTP（固定端口会与本机常驻生产实例冲突，见 docs/bugfix/ 2026-12-12）
HTTP_PORT=$(python3 -c 'import socket
s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')

echo "[3/4] 起服务 + /healthz 断言"
"$TMP/s3sync" -config "$TMP/config.yml" -http-port "$HTTP_PORT" -metrics-port 0 > "$LOG" 2>&1 &
SRV_PID=$!
for _ in $(seq 1 50); do
  curl -fsS "http://127.0.0.1:$HTTP_PORT/healthz" >/dev/null 2>&1 && break
  sleep 0.2
done
curl -fsS "http://127.0.0.1:$HTTP_PORT/healthz" >/dev/null || { echo "FAIL: /healthz 不通"; tail -20 "$LOG"; exit 1; }

echo "[4/4] 上传断言 + 静置幂等断言（约 90s）"
dd if=/dev/urandom of="$TMP/local/f1.bin" bs=1024 count=1 2>/dev/null
dd if=/dev/urandom of="$TMP/local/f2.bin" bs=1024 count=64 2>/dev/null
dd if=/dev/urandom of="$TMP/local/f3.bin" bs=1024 count=128 2>/dev/null

for _ in $(seq 1 100); do
  N=$(grep -c "f1.bin\|f2.bin\|f3.bin" "$LOG" || true)
  [ "$N" -ge 3 ] && break
  sleep 0.3
done
N=$(grep -c "f1.bin\|f2.bin\|f3.bin" "$LOG" || true)
[ "$N" -ge 3 ] || { echo "FAIL: 3 个文件未在服务日志出现（上传未发生）"; tail -20 "$LOG"; exit 1; }

M0=$(grep -c "checksums missmatch" "$LOG" || true)
sleep 90
M1=$(grep -c "checksums missmatch" "$LOG" || true)
if [ "$M1" -gt "$M0" ]; then
  echo "FAIL: 静置期新增 $((M1-M0)) 次 checksums missmatch（ETag 循环重传哨兵命中）"
  grep "checksums missmatch" "$LOG" | tail -5
  exit 1
fi

echo "E2E PASS: 健康 ✅ 上传 ✅ 静置零重传 ✅（前缀 $PREFIX 留在测试桶，可定期清理）"
