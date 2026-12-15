#!/usr/bin/env bash
# M1 验收：操作运行期间查看容器里 restic、rclone 的命令行参数，确认里面没有凭据（docs/05 §4）。
# 在 fn 上运行：bash argv-capture.sh <容器名> <秒数> <输出文件>
# 每 0.2 秒读一遍容器里全部进程的 /proc/<pid>/cmdline，去重后写进输出文件。
set -uo pipefail
NAME="${1:?容器名}"
SECS="${2:-30}"
OUT="${3:?输出文件}"
export DOCKER_CONFIG=/vol1/1000/.docker
: > "$OUT.raw"
end=$(( $(date +%s) + SECS ))
while [ "$(date +%s)" -lt "$end" ]; do
  sg docker -c "docker exec $NAME sh -c 'for p in /proc/[0-9]*; do [ -r \$p/cmdline ] && tr \"\\0\" \" \" < \$p/cmdline && echo; done'" >> "$OUT.raw" 2>/dev/null
  sleep 0.2
done
sort -u "$OUT.raw" | grep -v '^\s*$' > "$OUT"
rm -f "$OUT.raw"
echo "done $(wc -l < "$OUT") distinct command lines" >> "$OUT"
