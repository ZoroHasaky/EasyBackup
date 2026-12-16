#!/usr/bin/env bash
# 在 fn 上分别构建 amd64、arm64 镜像并检查（docs/05 M6-1）。在 fn 上运行：
#   bash multiarch.sh            进展写到 /vol1/1000/easybackup-ci/multiarch.status
# arm64 经 QEMU 运行：先用 tonistiigi/binfmt 注册 arm64 的模拟（重启 fn 后失效；撤掉用 --uninstall qemu-aarch64）。
# 代码包同 deploy.sh：/vol1/1000/easybackup-ci/easybackup-src.tar.gz。
set -uo pipefail
CI=/vol1/1000/easybackup-ci
W=$CI/multiarch
S=$CI/multiarch.status
export DOCKER_CONFIG=/vol1/1000/.docker
: > "$S"
log() { echo "$(date +%T) $*" >> "$S"; }
d() { sg docker -c "$*"; }

rm -rf "$W" && mkdir -p "$W"
tar -xzf "$CI/easybackup-src.tar.gz" -C "$W"
log "src: $(md5sum "$CI/easybackup-src.tar.gz" | cut -c1-12)"

if [ ! -e /proc/sys/fs/binfmt_misc/qemu-aarch64 ]; then
  ok=0
  for i in 1 2 3; do
    d "docker run --privileged --rm tonistiigi/binfmt --install arm64" >> "$S" 2>&1 && { ok=1; break; }
    sleep 10
  done
  [ $ok = 1 ] || { log "binfmt failed"; exit 1; }
fi
log "binfmt: $(cat /proc/sys/fs/binfmt_misc/qemu-aarch64 2>/dev/null | head -1)"

for arch in amd64 arm64; do
  ok=0
  for i in 1 2 3; do
    t0=$(date +%s)
    if d "cd '$W' && docker buildx build --platform linux/$arch --load -t easybackup:$arch -f deploy/Dockerfile \
      --build-arg GOPROXY=https://goproxy.cn,direct --build-arg ALPINE_MIRROR=mirrors.aliyun.com --build-arg VERSION=0.0.0-$arch ." \
      > "$W/build-$arch.log" 2>&1; then ok=1; break; fi
    log "build $arch failed attempt=$i: $(tail -3 "$W/build-$arch.log" | tr '\n' ' ')"
    sleep 15
  done
  [ $ok = 1 ] || { log "build $arch failed"; exit 1; }
  log "build $arch ok $(( $(date +%s) - t0 ))s size=$(d "docker images easybackup:$arch --format '{{.Size}}'")"
  log "$arch arch: $(d "docker image inspect -f '{{.Os}}/{{.Architecture}}' easybackup:$arch")"
  log "$arch versions: $(d "docker run --rm --platform linux/$arch easybackup:$arch version" 2>&1) | \
$(d "docker run --rm --platform linux/$arch --entrypoint restic easybackup:$arch version" 2>&1 | head -1) | \
$(d "docker run --rm --platform linux/$arch --entrypoint rclone easybackup:$arch version" 2>&1 | head -1)"
  log "$arch uname: $(d "docker run --rm --platform linux/$arch --entrypoint uname easybackup:$arch -m" 2>&1)"
done
log "multiarch done"
