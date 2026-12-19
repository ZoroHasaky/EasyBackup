#!/usr/bin/env bash
# 在 fn 上用和发布流水线相同的条件扫描镜像（docs/05 §9.1）：构建 amd64 镜像，Trivy 只看 HIGH、CRITICAL 中有修复版本的，
# 带上仓库里的 .trivyignore.yaml。用法：bash trivy-check.sh   进展写到 /vol1/1000/easybackup-ci/trivy.status
set -uo pipefail
CI=/vol1/1000/easybackup-ci
W=$CI/trivy-src
S=$CI/trivy.status
T=$CI/trivy
export DOCKER_CONFIG=/vol1/1000/.docker
: > "$S"
log() { echo "$(date +%T) $*" >> "$S"; }
rm -rf "$W" && mkdir -p "$W" && tar -xzf "$CI/easybackup-src.tar.gz" -C "$W"
log "src: $(md5sum "$CI/easybackup-src.tar.gz" | cut -c1-12)"
ok=0
for i in 1 2 3 4 5; do
  if sg docker -c "cd '$W' && docker buildx build --platform linux/amd64 --load -t easybackup:scan -f deploy/Dockerfile --no-cache-filter runtime \
    --build-arg GOPROXY=https://goproxy.cn,direct --build-arg ALPINE_MIRROR=mirrors.aliyun.com ." > "$W/build.log" 2>&1; then ok=1; break; fi
  log "build failed attempt=$i: $(tail -2 "$W/build.log" | tr '\n' ' ')"
  sleep 15
done
[ $ok = 1 ] || { log "build failed"; exit 1; }
log "built"
if [ ! -x "$T/trivy" ]; then
  mkdir -p "$T" && curl -fsSL --retry 5 --retry-all-errors -o "$T/t.tgz" \
    https://github.com/aquasecurity/trivy/releases/download/v0.70.0/trivy_0.70.0_Linux-64bit.tar.gz && tar -xzf "$T/t.tgz" -C "$T" trivy
fi
sg docker -c "TRIVY_CACHE_DIR=$T/cache '$T/trivy' image --severity HIGH,CRITICAL --ignore-unfixed --ignorefile '$W/.trivyignore.yaml' \
  --exit-code 1 --format table easybackup:scan" > "$T/scan.txt" 2>&1
log "trivy exit=$?"
grep -E "Total:|^│ [a-z]" "$T/scan.txt" | cut -c1-160 >> "$S"
log "done"
