#!/usr/bin/env bash
# 在 fn 上从代码包构建并启动 EasyBackup（docs/05 §2.4）。在 fn 上运行：
#   bash deploy.sh <实例目录> <端口> [test]
#   例：bash deploy.sh /vol1/1000/easybackup-ci/m1 18810 test  临时的验收实例，带 S3、WebDAV 测试端点（deploy/test/compose.yaml）
#       bash deploy.sh /vol1/1000/easybackup-ci/m3 18810 m3    同上，另外以可写方式挂载 /sources/m3（M3 验收）
#       bash deploy.sh /vol1/1000/easybackup-ci/m4 18810 m4    同 test，另外带 Mailpit 和回显服务（M4 验收，deploy/test/m4.yaml）
#       bash deploy.sh /vol1/1000/easybackup-ci/m5 18810 m5    同 test，另外带 OpenList（M5 验收，deploy/test/m5.yaml）
#       bash deploy.sh /vol1/1000/easybackup-ci/m7 18810 m7    同 m4，另外把 $W/sources/m7 挂到 /sources/m7（源文件检查的验收，docs/05 §14.8）
#       bash deploy.sh /vol1/1000/easybackup 8810              供用户试用的长期实例
# 代码包由开发机上的 dev/fn/push.sh 生成，上传到 /vol1/1000/easybackup-ci/easybackup-src.tar.gz。
# 构建很慢，进展追加到 <实例目录>.status，用 tail 查看，不要让远程命令一直挂着。
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
WITH_TEST="${3:-}"
CI=/vol1/1000/easybackup-ci
S="$W.status"
export DOCKER_CONFIG=/vol1/1000/.docker
# 容器名按实例区分，验收实例和试用实例可以同时运行
NAME="easybackup-$(basename "$W")"
[ "$W" = /vol1/1000/easybackup ] && NAME=easybackup

: > "$S"
log() { echo "$(date +%T) $*" >> "$S"; }
files="-f compose.yaml -f compose.override.yaml"
# test：带 S3、WebDAV 测试端点；m3：同时把 $W/sources/m3 以可写方式挂到 /sources/m3（恢复到原位置的验收）
{ [ "$WITH_TEST" = test ] || [ "$WITH_TEST" = m3 ] || [ "$WITH_TEST" = m4 ] || [ "$WITH_TEST" = m5 ] || [ "$WITH_TEST" = m7 ]; } && files="$files -f test/compose.yaml"
# m4、m7：另外带 Mailpit 和回显服务
{ [ "$WITH_TEST" = m4 ] || [ "$WITH_TEST" = m7 ]; } && files="$files -f test/m4.yaml"
# m5：另外带 OpenList
[ "$WITH_TEST" = m5 ] && files="$files -f test/m5.yaml"
# <实例目录>/compose.local.yaml 由用户自己维护（例如挂载要备份的真实目录），每次部署都带上，不会被覆盖
[ -f "$W/compose.local.yaml" ] && files="$files -f $W/compose.local.yaml"
dc() { sg docker -c "cd '$W/src/deploy' && docker compose -p '$NAME' $files $*"; }

# 每次换成新的代码；数据目录和 .env 在 src 外面，不受影响
mkdir -p "$W"
rm -rf "$W/src" && mkdir -p "$W/src"
tar -xzf "$CI/easybackup-src.tar.gz" -C "$W/src"
log "src: $(md5sum "$CI/easybackup-src.tar.gz" | cut -c1-12)"

cd "$W/src/deploy"
if [ ! -f "$W/.env" ]; then
  cp .env.example "$W/.env"
  sed -i "s|^DATA_DIR=.*|DATA_DIR=$W/data|; s|^CACHE_DIR=.*|CACHE_DIR=$W/cache|; s|^RESTORE_DIR=.*|RESTORE_DIR=$W/restore|; \
s|^EASYBACKUP_HTTP_PORT=.*|EASYBACKUP_HTTP_PORT=$PORT|; s|^GOPROXY=.*|GOPROXY=https://goproxy.cn,direct|" "$W/.env"
fi
# fn 连 dl-cdn.alpinelinux.org 经常超时，用阿里云的镜像（旧的 .env 里没有这一项时补上）
grep -q '^ALPINE_MIRROR=' "$W/.env" || echo 'ALPINE_MIRROR=' >> "$W/.env"
sed -i 's|^ALPINE_MIRROR=$|ALPINE_MIRROR=mirrors.aliyun.com|' "$W/.env"
# OpenList 的数据放在实例目录下（src 每次部署都会清空）。要随实例一起启动 OpenList，在 $W/.env 里加 COMPOSE_PROFILES=openlist
grep -q '^OPENLIST_DIR=' "$W/.env" || echo "OPENLIST_DIR=$W/openlist" >> "$W/.env"
sed -i "s|^OPENLIST_DIR=\./openlist$|OPENLIST_DIR=$W/openlist|" "$W/.env"
cp "$W/.env" .env
# 示例源目录：验收时检查初始化向导能列出它们、只读挂载生效
mkdir -p "$W/data" "$W/cache" "$W/restore" "$W/sources/photos" "$W/sources/documents"
cat > compose.override.yaml <<EOF
services:
  easybackup:
    container_name: $NAME
    volumes:
      - $W/sources/photos:/sources/photos:ro
      - $W/sources/documents:/sources/documents:ro
EOF
if [ "$WITH_TEST" = m3 ]; then
  mkdir -p "$W/sources/m3"
  echo "      - $W/sources/m3:/sources/m3" >> compose.override.yaml
fi
# m7：源文件检查的验收要在宿主机上改坏源文件，只读挂载在容器里，宿主机照样能写
if [ "$WITH_TEST" = m7 ]; then
  mkdir -p "$W/sources/m7" "$W/sources/m7rw"
  echo "      - $W/sources/m7:/sources/m7:ro" >> compose.override.yaml
  # 可写的源目录：覆盖源文件的验收（docs/05 §14.12）
  echo "      - $W/sources/m7rw:/sources/m7rw" >> compose.override.yaml
fi
log "env: $(grep -vE '^#|^$' .env | tr '\n' ' ')"
# 回显服务的程序（dev/m4/echo.go）：运行镜像里没有 Go，用构建镜像时同一个 golang 镜像编译
if [ "$WITH_TEST" = m4 ] || [ "$WITH_TEST" = m7 ]; then
  mkdir -p "$W/echo"
  grep -q '^EB_ECHO_DIR=' .env || echo "EB_ECHO_DIR=$W/echo" >> .env
  if ! sg docker -c "docker run --rm -v '$W/src':/src -v '$W/echo':/out -w /src -e CGO_ENABLED=0 -e GOPROXY=https://goproxy.cn,direct golang:1.27-alpine go build -o /out/echo dev/m4/echo.go" >> "$S" 2>&1; then
    log "build echo failed"
    exit 1
  fi
  log "echo built"
fi

# 飞牛的镜像加速 docker.fnnas.com 偶尔返回 401，失败后重试
ok=0
for i in 1 2 3 4 5; do
  if dc "up -d --build" > "$W/build.log" 2>&1; then ok=1; log "compose up ok attempt=$i"; break; fi
  log "compose up failed attempt=$i: $(tail -3 "$W/build.log" | tr '\n' ' ')"
  sleep 15
done
[ $ok = 1 ] || { log "deploy failed"; exit 1; }

h=
for i in $(seq 1 60); do
  h=$(sg docker -c "docker inspect -f '{{.State.Health.Status}}' $NAME" 2>/dev/null)
  [ "$h" = healthy ] && break
  sleep 1
done
log "health: $h"
log "versions: $(sg docker -c "docker exec $NAME easybackup version" 2>&1) | $(sg docker -c "docker exec $NAME restic version" 2>&1 | head -1) | $(sg docker -c "docker exec $NAME rclone version" 2>&1 | head -1)"
log "setup-code: $(sg docker -c "docker exec $NAME easybackup setup-code" 2>&1)"
log "image: $(sg docker -c "docker images easybackup:local --format '{{.Size}}'")"
log "deploy ready"
