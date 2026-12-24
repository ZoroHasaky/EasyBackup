#!/usr/bin/env bash
# 采集 restic 的真实输出，作为 server/internal/restic 解析测试的样本（docs/03 §1.2）。升级 restic 后重新采集。
# 在 fn 上用 easybackup 镜像里的 restic 运行，路径和容器里一致（/sources/...）：
#   bash restic-samples.sh <输出目录>
# 以普通用户（1000）运行，chmod 000 的文件才会读不了，得到 error 消息。
set -uo pipefail
OUT="${1:?输出目录}"
export DOCKER_CONFIG=/vol1/1000/.docker
W="$(mktemp -d /vol1/1000/easybackup-ci/samples-XXXX)"
mkdir -p "$W/src/photos/sub" "$W/repo" "$W/cache" "$W/restore" "$OUT"
# 大文件让 backup、restore 持续几秒，才能采到每秒一次的 status
head -c 400000000 /dev/urandom > "$W/src/photos/big1.bin"
head -c 200000000 /dev/urandom > "$W/src/photos/big2.bin"
echo hello > "$W/src/photos/a.txt"
echo world > "$W/src/photos/sub/b.txt"
echo secret > "$W/src/photos/unreadable.txt" && chmod 000 "$W/src/photos/unreadable.txt"
chmod -R a+rwX "$W/repo" "$W/cache" "$W/restore"

r() { # 名称 [环境变量…] -- restic 参数…
  local name="$1"; shift
  local envs=()
  while [ "$1" != -- ]; do envs+=(-e "$1"); shift; done
  shift
  sg docker -c "docker run --rm --user 1000:1000 --entrypoint restic \
    -e RESTIC_REPOSITORY=/repo -e RESTIC_PASSWORD=sample-pass-1 -e RESTIC_CACHE_DIR=/cache -e RESTIC_PROGRESS_FPS=1 \
    ${envs[*]:-} -v $W/src/photos:/sources/photos:ro -v $W/repo:/repo -v $W/cache:/cache -v $W/restore:/restore \
    easybackup:local --json $*" > "$OUT/$name.stdout" 2> "$OUT/$name.stderr"
  echo "$name: $?" | tee -a "$OUT/exit-codes.txt"
}
: > "$OUT/exit-codes.txt"
r cat-config-norepo -- cat config
r init -- init
r cat-config -- cat config
r cat-config-wrongpass RESTIC_PASSWORD=wrong -- cat config
r backup-first -- backup --host eb-sample --tag eb-plan-p1 /sources/photos
echo changed >> "$W/src/photos/a.txt"
r backup-second -- backup --host eb-sample --tag eb-plan-p1 /sources/photos
r snapshots -- snapshots
r stats -- stats --mode raw-data
r forget -- forget --tag eb-plan-p1 --group-by '""' --keep-tag eb-keep --keep-last 1
sid=$(sg docker -c "docker run --rm --user 1000:1000 --entrypoint restic -e RESTIC_REPOSITORY=/repo -e RESTIC_PASSWORD=sample-pass-1 -v $W/repo:/repo easybackup:local --json snapshots" | sed -n 's/.*"id":"\([0-9a-f]*\)".*/\1/p' | head -1)
r tag-add -- tag --add eb-keep "$sid"
r restore -- restore latest --target /restore/r1 --verify
# 源文件检查（docs/05 §14）：改一个字节并改回修改时间（疑似损坏），另一个文件正常修改，再强制重读后比较
id_of() { sg docker -c "docker run --rm --user 1000:1000 --entrypoint restic -e RESTIC_REPOSITORY=/repo -e RESTIC_PASSWORD=sample-pass-1 -v $W/repo:/repo easybackup:local --json snapshots $*" | grep -o '"id":"[0-9a-f]*"' | tail -1 | cut -d'"' -f4; }
base=$(id_of --tag eb-plan-p1)
m=$(stat -c %y "$W/src/photos/sub/b.txt")
printf 'W' | dd of="$W/src/photos/sub/b.txt" bs=1 seek=0 conv=notrunc 2>/dev/null
touch -d "$m" "$W/src/photos/sub/b.txt"
echo again >> "$W/src/photos/a.txt"
r backup-force -- backup --force --host eb-sample#scrub --tag eb-scrub-p1 /sources/photos
scrub=$(id_of --tag eb-scrub-p1)
r diff -- diff "$base" "$scrub"
r ls -- ls "$scrub"
r check -- check
r check-subset -- check --read-data-subset 10%
r prune -- prune
r unlock -- unlock
r snapshots-norepo RESTIC_REPOSITORY=/repo/nope -- snapshots
sg docker -c "docker run --rm --entrypoint restic easybackup:local version" > "$OUT/version.txt"
rm -rf "$W" 2>/dev/null || sg docker -c "docker run --rm -v $W:/w alpine rm -rf /w/repo /w/cache /w/restore" ; rm -rf "$W"
echo done >> "$OUT/exit-codes.txt"
