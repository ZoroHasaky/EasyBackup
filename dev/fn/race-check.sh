#!/usr/bin/env bash
# 在 fn 上用 golang 容器按 CI 的方式跑服务端测试（go test -race -p 1，带测试端点），排查只在 Linux 上出现的失败。
#   bash race-check.sh [次数]   结果写到 /vol1/1000/easybackup-ci/race.out
set -uo pipefail
CI=/vol1/1000/easybackup-ci
W=$CI/race-src
N=${1:-3}
export DOCKER_CONFIG=/vol1/1000/.docker
rm -rf "$W" && mkdir -p "$W" && tar -xzf "$CI/easybackup-src.tar.gz" -C "$W"
mkdir -p "$CI/race-cache/mod" "$CI/race-cache/build" "$CI/race-cache/engines"
sg docker -c "docker run --rm -v '$W':/src -v '$CI/race-cache/mod':/go/pkg/mod -v '$CI/race-cache/build':/root/.cache/go-build \
  -v '$CI/race-cache/engines':/engines -w /src -e GOPROXY=https://goproxy.cn,direct -e GOFLAGS=-buildvcs=false golang:1.27-alpine sh -c '
set -u
# -race 要 cgo；Docker Hub 上的 golang:1.27 在 fn 上拉不下来，用本机已有的 alpine 版装上 gcc
sed -i -E \"s,https?://[a-z-]*cdn.alpinelinux.org(/alpine)?,https://mirrors.aliyun.com/alpine,\" /etc/apk/repositories
apk add -q bash gcc musl-dev curl >/dev/null || exit 1
export CGO_ENABLED=1
ENGINES_DIR=/engines bash dev/get-engines.sh > /tmp/engines.log 2>&1 || { tail -5 /tmp/engines.log; exit 1; }
bash dev/endpoints.sh start > /tmp/ep.log 2>&1 || { tail -5 /tmp/ep.log; exit 1; }
cd server
for i in \$(seq 1 $N); do
  echo \"== run \$i\"
  go test -race -p 1 -count=1 ./... 2>&1 | grep -vE \"^(ok|\\?) \" | tail -60
done
'" > "$CI/race.out" 2>&1
echo "exit=$?" >> "$CI/race.out"
