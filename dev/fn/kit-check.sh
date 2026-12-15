#!/usr/bin/env bash
# M1 验收：只凭恢复凭据，用原版 restic（不经过 EasyBackup）列出仓库里的快照（docs/05 §4）。
# 在 fn 上运行：bash kit-check.sh <compose 项目名> <恢复凭据文件>...
#
# 05 §4 写的是 docker run restic/restic。fn 从 Docker Hub 拉镜像时每次都在下载层的中途 EOF，
# 所以改用官方发布页的 restic、rclone 二进制（校验 SHA-256），直接在 fn 上运行，效果相同：
# 都是原版 restic，配置全部来自恢复凭据。测试端点只在 compose 网络里，凭据里的主机名（eb-s3、eb-dav）
# 换成它们在这个网络里的 IP，其余照抄。
# EasyBackup 的自检会删掉自己的测试快照，M1 时仓库里还没有快照：先用原版 restic 备份一个小目录，
# 再用同样的凭据列出快照、恢复并比对，证明凭据足够打开仓库、读写数据。
set -uo pipefail
PROJECT="${1:?compose 项目名}"
shift
export DOCKER_CONFIG=/vol1/1000/.docker
W="$(mktemp -d /vol1/1000/easybackup-ci/kit-XXXX)"
get() { curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -o "$1" "$2"; }
get "$W/restic.bz2" https://github.com/restic/restic/releases/download/v0.20.0/restic_0.20.0_linux_amd64.bz2
echo "0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7  $W/restic.bz2" | sha256sum -c - || exit 1
bunzip2 "$W/restic.bz2" && chmod +x "$W/restic"
get "$W/rclone.zip" https://github.com/rclone/rclone/releases/download/v1.76.1/rclone-v1.76.1-linux-amd64.zip
echo "76e009a1d5d9325eeec3f9e0f6140c48f7b06a8cc66cec4d8ce8f1024ffa6c31  $W/rclone.zip" | sha256sum -c - || exit 1
(cd "$W" && unzip -q rclone.zip && mv rclone-v1.76.1-linux-amd64/rclone ./rclone && chmod +x rclone)
"$W/restic" version

ip() { sg docker -c "docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' ${PROJECT}-$1-1"; }
S3_IP=$(ip eb-s3)
DAV_IP=$(ip eb-dav)
host() { sed -e "s#//eb-s3:#//$S3_IP:#; s#//eb-dav:#//$DAV_IP:#"; }

mkdir -p "$W/src" && echo "kit-check $(date)" > "$W/src/hello.txt"
val() { sed -n "s/^$1：//p" "$2" | head -1; }
for kit in "$@"; do
  echo "== $(basename "$kit")"
  repo=$(val 仓库地址 "$kit" | host)
  pass=$(val 仓库密码 "$kit")
  if grep -q '^类型：S3' "$kit"; then
    lookup=$(sed -n 's/^寻址方式（s3.bucket-lookup）：//p' "$kit")
    env -i PATH=/usr/bin:/bin HOME="$W" RESTIC_REPOSITORY="$repo" RESTIC_PASSWORD="$pass" \
      AWS_ACCESS_KEY_ID="$(val 'Access Key' "$kit")" AWS_SECRET_ACCESS_KEY="$(val 'Secret Key' "$kit")" \
      sh -c "'$W/restic' --no-cache -o s3.bucket-lookup=$lookup backup -q '$W/src' && '$W/restic' --no-cache -o s3.bucket-lookup=$lookup snapshots && '$W/restic' --no-cache -o s3.bucket-lookup=$lookup restore latest -q --target '$W/out-s3' && diff -r '$W/src' '$W/out-s3$W/src' && echo restored-and-identical"
  else
    # 凭据里缩进 4 个空格的那一段就是 rclone.conf
    sed -n 's/^    //p' "$kit" | host > "$W/rclone.conf"
    env -i PATH="$W:/usr/bin:/bin" HOME="$W" RCLONE_CONFIG="$W/rclone.conf" RESTIC_REPOSITORY="$repo" RESTIC_PASSWORD="$pass" \
      sh -c "'$W/restic' --no-cache backup -q '$W/src' && '$W/restic' --no-cache snapshots && '$W/restic' --no-cache restore latest -q --target '$W/out-dav' && diff -r '$W/src' '$W/out-dav$W/src' && echo restored-and-identical"
  fi
  echo "exit=$?"
done
rm -rf "$W"
echo done
