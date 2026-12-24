#!/usr/bin/env bash
# M7 验收（docs/05 §14.8）：在 fn 上运行。bash m7-check.sh <实例目录> <端口> <管理员密码>
# 实例由 deploy.sh <实例目录> <端口> m7 部署并初始化过（S3 测试端点、Mailpit，/sources/m7 只读挂载着 <实例目录>/sources/m7）。
# 每一步的结果写到标准输出，以 ok / FAIL 开头；最后一行是汇总。
#
#   1. 几 GB 的源目录备份一次；检查一次没有发现，记下读取速度、耗时和容器的 CPU
#   2. 在宿主机上改坏 2 个文件（写 1 个字节后 touch -d 改回修改时间），另一个文件正常修改：检查只报告这 2 个，
#      （写文件会改 ctime，用户态改不回去；restic 判断文件变没变也看 ctime，所以检查之后的普通备份会重新读这两个文件、
#      存下坏的内容。真实的位衰减不改 ctime，不会这样。下面的步骤按这一点安排）
#      任务详情、概览和通知（Mailpit）里都能看到；仓库里没有留下临时快照
#   3. 检查进行中到点的备份排队，检查结束后运行，没有被跳过
#   4. 之后的普通备份以正常快照为基准，不是检查的临时快照（看快照的 parent）；从基准快照只恢复这 2 个文件，内容是好的
#   5. 用好的内容替换回去、备份一次后再检查：没有发现，概览的提示消失
#   6. 开着“忽略 inode 变化”的任务，检查照样能报告改坏的文件
#   7. 用 ionice -c3 运行的效果（只记录，不判定）
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
PASS="${3:?管理员密码}"
SIZE_MB="${SIZE_MB:-3072}"
export DOCKER_CONFIG=/vol1/1000/.docker
NAME="easybackup-$(basename "$W")"
API="http://127.0.0.1:$PORT/api/v1"
MAIL="http://127.0.0.1:${EB_MAIL_PORT:-18825}/api/v1"
SRC="$W/sources/m7"
JAR="$(mktemp)"
U=$(date +%H%M%S)
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
info() { echo "info $*"; }
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
wait_run() {
  for _ in $(seq 1 3600); do
    st=$(call GET "/runs/$1" | jq_ 'd.get("status","")' 2>/dev/null)
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
backup() { # backup PLAN -> 状态
  g=$(call POST "/plans/$1/run" | jq_ 'd["runs"][0]["id"]')
  wait_run "$g"
}
scrub() { # scrub PLAN -> 运行 ID
  call POST "/plans/$1/scrub" | jq_ 'd["id"]'
}
# corrupt 文件：中间写 1 个字节（取反），再把修改时间改回原值
corrupt() {
  m=$(stat -c %y "$1")
  python3 - "$1" <<'PY'
import sys
p = sys.argv[1]
with open(p, 'r+b') as f:
    f.seek(0, 2); n = f.tell(); f.seek(n // 2); b = f.read(1); f.seek(n // 2); f.write(bytes([b[0] ^ 0xff]))
PY
  touch -d "$m" "$1"
}
mails() { curl -s "$MAIL/messages?limit=50" | jq_ 'd["total"]'; }
mail_last() {
  id=$(curl -s "$MAIL/messages?limit=1" | jq_ 'd["messages"][0]["ID"]')
  curl -s "$MAIL/message/$id" | jq_ 'd["Subject"]+"\n"+d["Text"]'
}

call POST /auth/login "{\"username\":\"admin\",\"password\":\"$PASS\"}" > /dev/null

# ---- 准备：源目录、存储、仓库、通知渠道、任务 ----
mkdir -p "$SRC/photos"
if [ ! -f "$SRC/.ready-$SIZE_MB" ]; then
  rm -rf "$SRC/photos" && mkdir -p "$SRC/photos"
  # 几个大文件加几百个小文件：大文件看读取速度，小文件像照片目录
  n=$((SIZE_MB / 256))
  for i in $(seq 1 "$n"); do head -c 256M /dev/urandom > "$SRC/photos/big$i.bin"; done
  for i in $(seq 1 300); do head -c 200K /dev/urandom > "$SRC/photos/img$i.jpg"; done
  touch "$SRC/.ready-$SIZE_MB"
fi
info "source: $(du -sh "$SRC/photos" | cut -f1), $(find "$SRC/photos" -type f | wc -l) files"
SID=$(call POST /storages "{\"name\":\"m7-s3-$U\",\"type\":\"s3\",\"s3\":{\"preset\":\"minio\",\"endpoint\":\"http://eb-s3:9000\",\"bucket\":\"eb-test\",\"accessKey\":\"eb-test-key\"},\"secretKey\":\"eb-test-secret-123\"}" | jq_ 'd["id"]')
PW=$(call GET /repositories/password | jq_ 'd["password"]')
RID=$(call POST /repositories "{\"name\":\"m7-$U\",\"storageId\":\"$SID\",\"path\":\"m7/$U\",\"password\":\"$PW\",\"selftest\":false}" | jq_ 'd["repository"]["id"]')
MCH=$(call POST /notify/channels "{\"name\":\"邮件-$U\",\"type\":\"smtp\",\"config\":{\"host\":\"eb-mail\",\"port\":1025,\"security\":\"none\",\"from\":\"EasyBackup <eb@example.com>\",\"to\":[\"me@example.com\"]}}" | jq_ 'd["id"]')
PLAN=$(call POST /plans "{\"name\":\"m7-$U\",\"sources\":[\"m7/photos\"],\"targets\":[\"$RID\"],\"notify\":{\"channels\":[\"$MCH\"]},\"scrub\":{\"enabled\":true,\"cron\":\"0 4 1 * *\"}}" | jq_ 'd["id"]')
[ -n "$PLAN" ] && [ "$PLAN" != None ] && ok "任务已建，检查已开启（默认事件含 scrub：$(call GET "/plans/$PLAN" | jq_ '",".join(d["notify"]["events"])')）" || { bad "建任务失败"; exit 1; }

# ---- 1. 第一次备份；没有改动时检查没有发现 ----
st=$(backup "$PLAN"); [ "$st" = success ] && ok "第一次备份成功" || bad "第一次备份 $st"
cpu_log="$(mktemp)"
( while :; do d "stats --no-stream --format '{{.CPUPerc}}' $NAME" >> "$cpu_log" 2>/dev/null; sleep 5; done ) &
CPU_PID=$!
t0=$(date +%s)
RUN=$(scrub "$PLAN"); st=$(wait_run "$RUN")
t1=$(date +%s)
kill $CPU_PID 2>/dev/null
sum=$(call GET "/runs/$RUN" | jq_ 'd["summary"]')
n=$(echo "$sum" | python3 -c "import sys,ast; s=ast.literal_eval(sys.stdin.read()); print(s.get('suspectCount'), s['backup']['total_bytes_processed'], s['backup']['total_files_processed'])")
set -- $n
[ "$st" = success ] && [ "$1" = 0 ] && ok "没有改动时检查成功，没有发现" || bad "没有改动时检查 $st，发现 $1"
secs=$((t1 - t0)); [ $secs -gt 0 ] || secs=1
info "检查读取 $(( $2 / 1048576 )) MiB、$3 个文件，耗时 ${secs} 秒，约 $(( $2 / 1048576 / secs )) MiB/s；容器 CPU 峰值 $(sort -t% -k1 -n "$cpu_log" | tail -1)"

# ---- 2. 改坏 2 个文件，正常修改 1 个 ----
corrupt "$SRC/photos/img7.jpg"
corrupt "$SRC/photos/big1.bin"
head -c 200K /dev/urandom > "$SRC/photos/img9.jpg"
m0=$(mails)
RUN=$(scrub "$PLAN")
# 3. 检查进行中立即运行一次备份：排队，不被跳过
sleep 3
B=$(call POST "/plans/$PLAN/run" | jq_ 'd["runs"][0]["id"]')
bst=$(call GET "/runs/$B" | jq_ 'd["status"]')
[ "$(call GET "/runs/$RUN" | jq_ 'd["status"]')" = running ] && [ "$bst" = queued ] && ok "检查进行中的备份在排队" || bad "检查进行中的备份是 $bst"
st=$(wait_run "$RUN")
paths=$(call GET "/runs/$RUN" | jq_ '",".join(sorted(x["path"] for x in d["summary"]["suspects"]))+" changed="+str(d["summary"]["changed"])')
[ "$st" = warning ] && [ "$paths" = "/sources/m7/photos/big1.bin,/sources/m7/photos/img7.jpg changed=1" ] && ok "只报告改坏的 2 个文件（$paths）" || bad "检查 $st：$paths"
bst=$(wait_run "$B")
[ "$bst" = success ] && ok "排队的备份在检查结束后完成" || bad "排队的备份 $bst"
# 直接用容器里的 restic 列快照（rclone serve s3 的目录缓存可能是旧的）
rs() { d "exec -e AWS_ACCESS_KEY_ID=eb-test-key -e AWS_SECRET_ACCESS_KEY=eb-test-secret-123 -e RESTIC_PASSWORD=$PW   -e RESTIC_REPOSITORY=s3:http://eb-s3:9000/eb-test/m7/$U $NAME restic --no-cache --json -o s3.bucket-lookup=path -o s3.region=us-east-1 $*"; }
snaps=$(rs snapshots)
counts=$(echo "$snaps" | jq_ 'str(len(d))+" "+str(sum(1 for x in d if any(t.startswith("eb-scrub-") for t in x.get("tags") or [])))')
set -- $counts
[ "$1" = 2 ] && [ "$2" = 0 ] && ok "仓库里是 2 个正常快照，没有临时快照" || bad "仓库里有 $1 个快照，其中临时的 $2 个"
# 检查之后那次备份的 parent 是第一次备份的快照，不是检查的临时快照
pp=$(echo "$snaps" | jq_ 'sorted(d, key=lambda x: x["time"])[0]["id"][:8]+" "+(sorted(d, key=lambda x: x["time"])[-1].get("parent") or "-")[:8]')
set -- $pp
[ "$1" = "$2" ] && ok "检查之后的备份以第一次备份为基准（parent $2）" || bad "检查之后的备份的 parent 是 $2，第一次备份是 $1"
plan=$(call GET "/plans/$PLAN")
echo "$plan" | jq_ 'd["lastScrub"]["status"]' | grep -q warning && ok "任务详情的最近一次检查是有警告" || bad "任务详情没有显示检查结果"
call GET /overview | jq_ '[a["count"] for a in d["alerts"] if a["kind"]=="scrub_found" and a["id"]=="'"$PLAN"'"]' | grep -q '\[2\]' && ok "概览提示 2 个文件" || bad "概览没有提示"
sleep 5
m1=$(mails)
body=$(mail_last)
[ $((m1 - m0)) -ge 1 ] && echo "$body" | grep -q "源文件疑似损坏" && echo "$body" | grep -q "img7.jpg" && ok "邮件通知里有疑似损坏的文件" || bad "邮件通知：$((m1 - m0)) 封，$(echo "$body" | head -1)"

# ---- 4. 普通备份不沿用坏的内容；只恢复这 2 个文件 ----
unmod=$(call GET "/runs/$B" | jq_ 'd["summary"]["backup"]["files_unmodified"]')
info "检查后的备份：files_unmodified=$unmod（img9 改过；big1、img7 的 ctime 被模拟损坏改了，也会重新读，存下坏的内容）"
RR=$(call POST "/plans/$PLAN/scrub/restore" '{}' | jq_ 'd["id"]')
st=$(wait_run "$RR")
target=$(call GET "/runs/$RR" | jq_ 'd["summary"]["target"]')
restored=$(d "exec $NAME sh -c 'find $target -type f | wc -l'")
[ "$st" = success ] && [ "$restored" = 2 ] && ok "只恢复了 2 个文件" || bad "恢复 $st，$restored 个文件"
good=1
for f in big1.bin img7.jpg; do
  # 恢复出来的和当初备份的一样（坏的版本和它不同）
  a=$(d "exec $NAME sha256sum $target/sources/m7/photos/$f" | cut -d' ' -f1)
  b=$(sha256sum "$SRC/photos/$f" | cut -d' ' -f1)
  [ "$a" != "$b" ] || good=0
done
[ $good = 1 ] && ok "恢复出来的内容和现在坏掉的不同" || bad "恢复出来的和坏的一样"

# ---- 5. 用好的内容替换回去，再检查没有发现，提示消失 ----
for f in big1.bin img7.jpg; do
  m=$(stat -c %y "$SRC/photos/$f")
  d "exec $NAME cat $target/sources/m7/photos/$f" > "$SRC/photos/$f"
  touch -d "$m" "$SRC/photos/$f"
done
st=$(backup "$PLAN"); [ "$st" = success ] || bad "替换回去后的备份 $st"
RUN=$(scrub "$PLAN"); st=$(wait_run "$RUN")
[ "$st" = success ] && ok "替换回去后检查没有发现" || bad "替换回去后检查 $st：$(call GET "/runs/$RUN" | jq_ 'd["summary"].get("suspectCount")')"
call GET /overview | jq_ '[a for a in d["alerts"] if a["kind"]=="scrub_found" and a["id"]=="'"$PLAN"'"]' | grep -q '^\[\]$' && ok "概览的提示消失" || bad "概览仍有提示"

# ---- 6. 忽略 inode 变化的任务 ----
# 用一个单独的小目录，前面模拟损坏改过 ctime 的文件不掺进来
rm -rf "$SRC/inode" && mkdir -p "$SRC/inode"
for i in 1 2 3; do head -c 200K /dev/urandom > "$SRC/inode/f$i.jpg"; done
P2=$(call POST /plans "{\"name\":\"m7-inode-$U\",\"sources\":[\"m7/inode\"],\"targets\":[\"$RID\"],\"options\":{\"ignoreInode\":true}}" | jq_ 'd["id"]')
st=$(backup "$P2")
corrupt "$SRC/inode/f2.jpg"
RUN=$(scrub "$P2"); st=$(wait_run "$RUN")
paths=$(call GET "/runs/$RUN" | jq_ '",".join(x["path"] for x in d["summary"]["suspects"])')
[ "$st" = warning ] && [ "$paths" = /sources/m7/inode/f2.jpg ] && ok "开着“忽略 inode 变化”时照样报告" || bad "忽略 inode：$st $paths"

# ---- 7. ionice -c3（只记录） ----
if d "exec $NAME ionice -c3 true" 2>/dev/null; then
  info "容器里 ionice -c3 可以运行（busybox）；是否降低了 IO 优先级取决于宿主机的 IO 调度器：$(cat /sys/block/$(lsblk -no pkname "$(df --output=source /vol1 | tail -1)" 2>/dev/null | head -1)/queue/scheduler 2>/dev/null || echo 未知)"
else
  info "容器里不能运行 ionice -c3"
fi

d "exec $NAME rm -rf /restore/m7-*" 2>/dev/null
echo "summary: $fails failed"
exit $fails
