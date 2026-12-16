#!/usr/bin/env bash
# 镜像的冒烟检查（CI 和发布流水线共用）：启动容器，等到 healthy，核对版本号、内置的 restic 和 rclone、初始化码。
# 用法：bash scripts/smoke-image.sh <镜像> <期望的版本号>
set -euo pipefail
image="${1:?镜像}"
want="${2:?版本号}"
name="eb-smoke-$$"
tmp="$(mktemp -d)"
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; sudo rm -rf "$tmp" 2>/dev/null || rm -rf "$tmp"' EXIT
mkdir -p "$tmp/data" "$tmp/cache" "$tmp/restore"

# 与 deploy/release/docker-compose.yml 相同的限制
docker run -d --name "$name" -p 127.0.0.1:18810:8810 --tmpfs /tmp --tmpfs /run/easybackup:mode=0700 \
  --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --security-opt no-new-privileges:true \
  -v "$tmp/data:/data" -v "$tmp/cache:/cache" -v "$tmp/restore:/restore" "$image" >/dev/null

info=
for _ in $(seq 1 60); do
  info="$(curl -fs http://127.0.0.1:18810/api/v1/system/info 2>/dev/null)" && break
  sleep 1
done
if [[ -z "$info" ]]; then docker logs "$name"; exit 1; fi
echo "system/info: $info"
grep -q "\"version\":\"$want\"" <<< "$info" || { echo "version is not $want"; exit 1; }
grep -q '"setupRequired":true' <<< "$info" || { echo "setupRequired is not true"; exit 1; }

docker exec "$name" easybackup version
docker exec "$name" restic version | grep -q '^restic 0\.20\.0 ' || { echo "unexpected restic version"; exit 1; }
docker exec "$name" rclone version | head -1 | grep -q '^rclone v1\.76\.1$' || { echo "unexpected rclone version"; exit 1; }
code="$(docker exec "$name" easybackup setup-code)"
[[ -n "$code" ]] || { echo "no setup code"; exit 1; }

# HEALTHCHECK 的第一次检查在启动 30 秒后
health=
for _ in $(seq 1 90); do
  health="$(docker inspect -f '{{.State.Health.Status}}' "$name")"
  [[ "$health" == healthy ]] && break
  sleep 1
done
[[ "$health" == healthy ]] || { echo "health: $health"; docker logs "$name"; exit 1; }
# 页面能打开
curl -fs http://127.0.0.1:18810/ | grep -q '<div id="app">' || { echo "web ui missing"; exit 1; }
echo "smoke ok"
