#!/usr/bin/env bash
# 在本机起 S3 和 WebDAV 测试端点（docs/05 §2.4、M1-8），都用 dev/bin 下的 rclone：
#   S3     http://127.0.0.1:19000   Access Key eb-test-key / Secret Key eb-test-secret-123，桶就是目录
#   WebDAV http://127.0.0.1:19001   用户 eb-dav / 密码 eb-dav-pass-123
# 数据在 dev/data/endpoints/。用法：bash dev/endpoints.sh start|stop|status
# fn 上的同一组端点用 deploy/test/compose.yaml（镜像里自带的 rclone）。
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
rclone="$root/dev/bin/rclone"
[[ -x "$rclone.exe" ]] && rclone="$rclone.exe"
data="$root/dev/data/endpoints"
pids="$data/pids"
export S3_PORT="${S3_PORT:-19000}" DAV_PORT="${DAV_PORT:-19001}"

start() {
  [[ -x "$rclone" ]] || { echo "rclone not found, run: bash dev/get-engines.sh" >&2; exit 1; }
  mkdir -p "$data/s3/eb-test" "$data/dav" "$pids"
  # 不读用户自己的 rclone 配置
  export RCLONE_CONFIG="$data/empty.conf"
  : > "$RCLONE_CONFIG"
  "$rclone" serve s3 "$data/s3" --addr "127.0.0.1:$S3_PORT" --auth-key eb-test-key,eb-test-secret-123 \
    --force-path-style --vfs-cache-mode writes --log-file "$data/s3.log" &
  echo $! > "$pids/s3"
  "$rclone" serve webdav "$data/dav" --addr "127.0.0.1:$DAV_PORT" --user eb-dav --pass eb-dav-pass-123 \
    --log-file "$data/dav.log" &
  echo $! > "$pids/dav"
  for i in $(seq 1 30); do
    if curl -s -o /dev/null "http://127.0.0.1:$S3_PORT/" && curl -s -o /dev/null "http://127.0.0.1:$DAV_PORT/"; then
      echo "s3:  http://127.0.0.1:$S3_PORT  (eb-test-key / eb-test-secret-123, bucket eb-test)"
      echo "dav: http://127.0.0.1:$DAV_PORT  (eb-dav / eb-dav-pass-123)"
      return
    fi
    sleep 0.3
  done
  echo "endpoints did not start, see $data/*.log" >&2
  exit 1
}

stop() {
  for f in "$pids"/*; do
    [[ -f "$f" ]] || continue
    kill "$(cat "$f")" 2>/dev/null || true
    rm -f "$f"
  done
  # Git Bash 里 kill 结束的是 bash 的包装进程，rclone.exe 可能还在
  if command -v taskkill >/dev/null; then
    for port in "$S3_PORT" "$DAV_PORT"; do
      pid=$(netstat -ano 2>/dev/null | grep -E "127\.0\.0\.1:$port .*LISTENING" | awk '{print $NF}' | head -1)
      [[ -n "$pid" ]] && taskkill //F //PID "$pid" >/dev/null 2>&1 || true
    done
  fi
  echo stopped
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  status)
    curl -s -o /dev/null -w "s3 %{http_code}\n" "http://127.0.0.1:$S3_PORT/" || echo "s3 down"
    curl -s -o /dev/null -w "dav %{http_code}\n" "http://127.0.0.1:$DAV_PORT/" || echo "dav down"
    ;;
  *) echo "usage: bash dev/endpoints.sh start|stop|status" >&2; exit 2 ;;
esac
