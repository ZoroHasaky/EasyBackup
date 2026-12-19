#!/usr/bin/env bash
# 下载快照（docs/03 §6.1）的验收：在 fn 上运行，用 deploy.sh … test 起的临时实例（带 S3 测试端点）。
#   bash deploy.sh /vol1/1000/easybackup-ci/dl 18810 test && bash dl-check.sh
#   1. 备份一个约 300 MB 的目录（照片、中文文件名、空目录、符号链接），下载成 zip 和 tar，解压后与源目录 diff -r 一致
#   2. 下载期间容器的 /cache、/data 没有变大（不落盘），内存不随快照大小增长
#   3. 下载期间立即运行任务：备份排队，等下载结束后才开始；check=true 返回 409 repository_busy
#   4. 下载中途断开：restic 进程退出，仓库锁释放，之后可以照常备份
set -uo pipefail
CI=/vol1/1000/easybackup-ci
W=$CI/dl
NAME=easybackup-dl
PORT=18810
export DOCKER_CONFIG=/vol1/1000/.docker
API="http://127.0.0.1:$PORT/api/v1"
JAR="$(mktemp)"
PASS="dl-admin-pass-$(date +%s)"
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
wait_run() {
  for _ in $(seq 1 "${2:-600}"); do
    st=$(call GET "/runs/$1" | jq -r '.status // ""')
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}

# 源目录：deploy.sh 把 $W/sources/photos 只读挂到 /sources/photos
SRC=$W/sources/photos
# 目录本身是挂载点，只清空内容
mkdir -p "$SRC" && find "$SRC" -mindepth 1 -delete && mkdir -p "$SRC/2024/空目录" "$SRC/文档"
for i in 1 2 3; do head -c $((100 * 1024 * 1024)) /dev/urandom > "$SRC/2024/video-$i.mp4"; done
for i in $(seq 1 200); do head -c 4096 /dev/urandom > "$SRC/2024/img-$i.jpg"; done
echo "家里的照片" > "$SRC/文档/说明 (1).txt"
ln -s "说明 (1).txt" "$SRC/文档/link.txt"
du -sh "$SRC" | sed 's/^/source: /'

for _ in $(seq 1 60); do curl -fs "$API/system/info" > /dev/null && break; sleep 1; done
CODE=$(d "exec $NAME easybackup setup-code" | tr -d '\r\n ')
call POST /setup "{\"setupCode\":\"$CODE\",\"username\":\"admin\",\"password\":\"$PASS\",\"instanceName\":\"DL\"}" | jq -e '.username == "admin"' > /dev/null \
  && ok "setup" || { bad "setup"; exit 1; }
SID=$(call POST /storages '{"name":"s3","type":"s3","s3":{"preset":"minio","endpoint":"http://eb-s3:9000","bucket":"eb-test","accessKey":"eb-test-key"},"secretKey":"eb-test-secret-123"}' | jq -r .id)
RID=$(call POST /repositories "{\"name\":\"photos\",\"storageId\":\"$SID\",\"path\":\"dl/photos-$(date +%s)\",\"password\":\"$(call GET /repositories/password | jq -r .password)\"}" | jq -r .repository.id)
PID=$(call POST /plans "{\"name\":\"照片\",\"sources\":[\"photos\"],\"targets\":[\"$RID\"]}" | jq -r .id)
r=$(call POST "/plans/$PID/run" | jq -r '.runs[0].id'); st=$(wait_run "$r")
[ "$st" = success ] && ok "backup $st" || { bad "backup $st"; exit 1; }
SNAP=$(call GET "/repositories/$RID/snapshots" | jq -r '.[0].id')
SHORT=${SNAP:0:8}
DL="$API/repositories/$RID/snapshots/$SNAP/download"

# ── 1. zip 和 tar ─────────────────────────────────────────
O=$W/out; rm -rf "$O"; mkdir -p "$O"
code=$(curl -s -b "$JAR" -o /dev/null -w '%{http_code}' "$DL?check=true")
[ "$code" = 204 ] && ok "check=true -> 204" || bad "check=true -> $code"
cache0=$(d "exec $NAME du -sk /cache /data" | awk '{s+=$1} END {print s}')
( while sleep 0.5; do d "stats --no-stream --format '{{.MemUsage}}' $NAME" | awk '{print $1}'; done ) > "$O/mem.txt" 2>/dev/null &
MEM=$!
for f in zip tar; do
  start=$(date +%s%N)
  hdr=$(curl -s -b "$JAR" -D - -o "$O/snap.$f" -w '%{http_code}' "$DL?format=$f")
  ms=$((($(date +%s%N) - start) / 1000000))
  size=$(stat -c %s "$O/snap.$f")
  echo "$hdr" | grep -qi "^Content-Disposition: attachment; filename=.*filename\*=UTF-8''%E7%85%A7%E7%89%87-.*-$SHORT\.$f" \
    && ok "$f: filename 照片-…-$SHORT.$f" || bad "$f: headers $(echo "$hdr" | tr '\r\n' '  ' | head -c 400)"
  ok "$f: $((size / 1024 / 1024)) MB in ${ms} ms ($((size / 1024 / ms)) MB/s)"
  mkdir -p "$O/$f"
  if [ $f = zip ]; then unzip -q "$O/snap.zip" -d "$O/zip"; else tar -xf "$O/snap.tar" -C "$O/tar"; fi
  # zip 里的符号链接解压后是什么取决于解压工具，只在 tar 里检查
  if [ $f = tar ]; then
    out=$(diff -r --no-dereference "$SRC" "$O/tar/sources/photos" 2>&1)
  else
    out=$(diff -r --exclude=link.txt "$SRC" "$O/zip/sources/photos" 2>&1)
  fi
  [ -z "$out" ] && ok "$f: extracted files identical to the source (diff -r)" || bad "$f: diff: $(echo "$out" | head -5)"
done
kill $MEM 2>/dev/null
[ -L "$O/tar/sources/photos/文档/link.txt" ] && ok "tar: symlink kept" || bad "tar: symlink missing"
[ -d "$O/zip/sources/photos/2024/空目录" ] && [ -d "$O/tar/sources/photos/2024/空目录" ] && ok "empty directory kept in both" || bad "empty directory"
cache1=$(d "exec $NAME du -sk /cache /data" | awk '{s+=$1} END {print s}')
grow=$(( (cache1 - cache0) / 1024 ))
[ "$grow" -lt 50 ] && ok "/cache and /data grew ${grow} MB during the downloads (no spooling to disk)" || bad "/cache and /data grew ${grow} MB"
echo "memory during downloads: $(sort -h "$O/mem.txt" | tail -1)"

# ── 2. 下载期间运行任务、再检查 ───────────────────────────
# 限速后下载约 30 秒，比等锁的 15 秒长
curl -s -b "$JAR" --limit-rate 10M -o /dev/null "$DL?format=tar" &
CURL=$!
sleep 3
code=$(curl -s -b "$JAR" -o "$O/busy.json" -w '%{http_code}' "$DL?check=true")
[ "$code" = 409 ] && [ "$(jq -r .error.code "$O/busy.json")" = repository_busy ] && ok "second download while downloading -> 409 repository_busy" || bad "busy: $code $(cat "$O/busy.json")"
echo "更新 $(date)" >> "$SRC/文档/说明 (1).txt"
r=$(call POST "/plans/$PID/run" | jq -r '.runs[0].id')
sleep 3
st=$(call GET "/runs/$r" | jq -r .status)
[ "$st" = queued ] && ok "backup waits while downloading ($st)" || bad "backup during download: $st"
wait $CURL
st=$(wait_run "$r")
[ "$st" = success ] && ok "backup ran after the download finished ($st)" || bad "backup after download: $st"

# ── 3. 中途断开 ───────────────────────────────────────────
curl -s -b "$JAR" --limit-rate 5M -o /dev/null --max-time 4 "$DL?format=zip"
sleep 2
n=$(d "exec $NAME sh -c 'pgrep -x restic | wc -l'" | tr -d '\r')
[ "${n:-0}" = 0 ] && ok "restic exited after the client went away" || bad "restic still running ($n)"
code=$(curl -s -b "$JAR" -o /dev/null -w '%{http_code}' "$DL?check=true")
[ "$code" = 204 ] && ok "repository free again after an aborted download" || bad "after abort: $code"
r=$(call POST "/plans/$PID/run" | jq -r '.runs[0].id'); st=$(wait_run "$r")
[ "$st" = success ] && ok "backup after the aborted download $st" || bad "backup after abort: $st"
d "logs $NAME" 2>&1 | grep -E "snapshot download" | tail -4

rm -rf "$O" "$JAR"
echo "done: $fails failed"
