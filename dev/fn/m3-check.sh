#!/usr/bin/env bash
# M3 验收（docs/05 §6）：在 fn 上运行。bash m3-check.sh <实例目录> <端口> <管理员密码>
# 实例由 deploy.sh <实例目录> <端口> m3 部署：源目录 /sources/m3 以可写方式挂载（恢复到原位置要求可写）。
# 每一步的结果写到标准输出，以 ok / FAIL 开头；最后一行是汇总。
#
#   1. 准备属主、权限各不相同的源文件（含 0600 的 root 文件、uid 1234 的文件、符号链接、空目录），留一份副本
#   2. 备份到测试端点的 S3 仓库；恢复到 /restore 下的新目录，与副本 diff -r 一致，属主和权限一致
#   3. 改坏一个文件后恢复到原位置，文件被还原
#   4. 备份进行中 docker kill：重启后记录是“已中断”，再次运行成功，restic check 通过
#   5. 备份进行中 docker stop：restic 在宽限时间内退出，仓库里没有留下锁
#   6. 删除快照后清理，仓库占用下降；校验按计划运行
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
PASS="${3:?管理员密码}"
export DOCKER_CONFIG=/vol1/1000/.docker
NAME="easybackup-$(basename "$W")"
API="http://127.0.0.1:$PORT/api/v1"
SRC="$W/sources/m3"
JAR="$(mktemp)"
U=$(date +%H%M%S)
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
d() { sg docker -c "docker $*"; }
call() { # call METHOD PATH [JSON]
  curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"
}
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
wait_run() { # wait_run RUN_ID [秒数] -> 状态
  local id="$1" n="${2:-300}" st
  for _ in $(seq 1 "$n"); do
    st=$(call GET "/runs/$id" | jq_ 'd.get("status","")' 2>/dev/null)
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
wait_healthy() {
  for _ in $(seq 1 90); do
    [ "$(d "inspect -f '{{.State.Health.Status}}' $NAME" 2>/dev/null)" = healthy ] && return 0
    sleep 1
  done
  return 1
}
login() { call POST /auth/login "{\"username\":\"admin\",\"password\":\"$PASS\"}" > /dev/null; }
locks() { d "exec ${NAME}-eb-s3-1 sh -c 'find /srv/s3/eb-test/m3/$U -path \"*/locks/*\" -type f | wc -l'"; }
repo_size() { call GET "/repositories/$RID" | jq_ 'd.get("stats",{}).get("totalSize",0)'; }

login
# 1. 源文件：在容器里以 root 创建，属主和权限各不相同
d "exec $NAME sh -c 'set -e; D=/sources/m3; rm -rf \$D/*; mkdir -p \$D/docs/sub \$D/empty \$D/private
  head -c 3000000 /dev/urandom > \$D/docs/big.bin; echo hello > \$D/docs/sub/note.txt
  echo secret > \$D/private/key.txt; chmod 600 \$D/private/key.txt; chmod 700 \$D/private
  echo user > \$D/docs/user.txt; chown 1234:5678 \$D/docs/user.txt; chmod 640 \$D/docs/user.txt
  ln -s sub/note.txt \$D/docs/link; touch -d \"2020-01-02 03:04:05\" \$D/docs/sub/note.txt'" || bad "create sources"
rm -rf "$W/copy"
d "exec $NAME sh -c 'cd /sources && tar -cf - m3'" > "$W/copy.tar"
mkdir -p "$W/copy" && d "run --rm -v $W:/w --entrypoint sh easybackup:local -c 'cd /w/copy && tar -xpf /w/copy.tar'" && ok "copy of the sources kept" || bad "copy"

# 存储、仓库、任务
SID=$(call POST /storages "{\"name\":\"m3-s3-$U\",\"type\":\"s3\",\"s3\":{\"preset\":\"minio\",\"endpoint\":\"http://eb-s3:9000\",\"bucket\":\"eb-test\",\"accessKey\":\"eb-test-key\"},\"secretKey\":\"eb-test-secret-123\"}" | jq_ 'd["id"]')
PW=$(call GET /repositories/password | jq_ 'd["password"]')
RID=$(call POST /repositories "{\"name\":\"m3-repo-$U\",\"storageId\":\"$SID\",\"path\":\"m3/$U\",\"password\":\"$PW\",\"selftest\":false}" | jq_ 'd["repository"]["id"]')
PID=$(call POST /plans "{\"name\":\"m3-$U\",\"sources\":[\"m3\"],\"targets\":[\"$RID\"]}" | jq_ 'd["id"]')
[ -n "$PID" ] && ok "storage, repository, plan" || bad "setup: $SID $RID $PID"
backup() { # -> 第一条运行的 ID
  call POST "/plans/$PID/run" | jq_ 'd["runs"][0]["id"]'
}

# 2. 备份，恢复到新目录，diff -r，属主和权限
R=$(backup); st=$(wait_run "$R")
[ "$st" = success ] && ok "backup" || bad "backup: $st"
SNAP=$(call GET "/runs/$R" | jq_ 'd["snapshotId"]')
call POST "/repositories/$RID/refresh" > /dev/null; sleep 3
R=$(call POST "/repositories/$RID/snapshots/$SNAP/restore" '{"target":"new","verify":true}' | jq_ 'd["id"]')
st=$(wait_run "$R")
TARGET=$(call GET "/runs/$R" | jq_ 'd["summary"]["target"]')
[ "$st" = success ] && ok "restore to a new directory ($TARGET)" || bad "restore new: $st $(call GET "/runs/$R" | jq_ 'd.get("error","")')"
HOSTDIR="$W/restore/${TARGET#/restore/}/sources/m3"
if d "run --rm -v $W:/w --entrypoint diff easybackup:local -r /w/copy/m3 /w/${HOSTDIR#$W/}" > /dev/null; then ok "diff -r: identical"; else bad "diff -r differs"; fi
stat_all() { d "run --rm -v $W:/w --entrypoint sh easybackup:local -c 'cd $1 && find . -exec stat -c \"%n %u:%g %a %Y\" {} + | sort'"; }
if diff <(stat_all /w/copy/m3) <(stat_all "/w/${HOSTDIR#$W/}") > "$W/stat.diff"; then ok "owners, modes and mtimes identical"; else bad "owners/modes differ: $(head -5 "$W/stat.diff" | tr '\n' ' ')"; fi

# 3. 恢复到原位置：改坏文件后还原
d "exec $NAME sh -c 'echo broken > /sources/m3/docs/sub/note.txt; rm /sources/m3/private/key.txt'"
R=$(call POST "/repositories/$RID/snapshots/$SNAP/restore" '{"target":"original"}' | jq_ 'd["id"]')
st=$(wait_run "$R")
got=$(d "exec $NAME sh -c 'cat /sources/m3/docs/sub/note.txt; stat -c %a /sources/m3/private/key.txt'" | tr '\n' ' ')
[ "$st" = success ] && [ "$got" = "hello 600 " ] && ok "restore to the original location repaired the files" || bad "restore original: $st [$got]"

# 4. 备份进行中 docker kill
d "exec $NAME sh -c 'head -c 400000000 /dev/urandom > /sources/m3/docs/huge.bin'"
R=$(backup)
for _ in $(seq 1 30); do [ "$(call GET "/runs/$R" | jq_ 'd["status"]')" = running ] && break; sleep 1; done
sleep 3
d "kill $NAME" > /dev/null
d "start $NAME" > /dev/null
wait_healthy || bad "not healthy after kill"
login
st=$(call GET "/runs/$R" | jq_ 'd["status"]')
[ "$st" = interrupted ] && ok "after docker kill the run is interrupted" || bad "after kill: $st"
echo "     locks left by the killed restic: $(locks)"
R=$(backup); st=$(wait_run "$R")
[ "$st" = success ] && ok "backup after kill succeeds" || bad "backup after kill: $st $(call GET "/runs/$R" | jq_ 'd.get("error","")')"
R=$(call POST "/repositories/$RID/check" | jq_ 'd["id"]'); st=$(wait_run "$R")
[ "$st" = success ] && ok "restic check passes after kill" || bad "check after kill: $st"

# 5. 备份进行中 docker stop：宽限时间内退出，没有锁
d "exec $NAME sh -c 'head -c 400000000 /dev/urandom > /sources/m3/docs/huge2.bin'"
R=$(backup)
for _ in $(seq 1 30); do [ "$(call GET "/runs/$R" | jq_ 'd["status"]')" = running ] && break; sleep 1; done
sleep 3
t0=$(date +%s); d "stop $NAME" > /dev/null; t1=$(date +%s)
echo "     docker stop took $((t1 - t0)) s"
n=$(locks)
[ "$n" = 0 ] && [ $((t1 - t0)) -lt 60 ] && ok "after docker stop: no lock left, stopped in $((t1 - t0)) s" || bad "after stop: $n lock(s), $((t1 - t0)) s"
d "logs --tail 30 $NAME" 2>&1 | grep -iE "shutting|interrupt" | tail -3 | sed 's/^/     /'
d "start $NAME" > /dev/null; wait_healthy; login
st=$(call GET "/runs/$R" | jq_ 'd["status"]')
[ "$st" = interrupted ] && ok "after docker stop the run is interrupted" || bad "after stop: $st"

# 6. 删除快照后清理，占用下降；校验按计划运行
R=$(backup); wait_run "$R" > /dev/null
d "exec $NAME sh -c 'rm -f /sources/m3/docs/huge.bin /sources/m3/docs/huge2.bin'"
R=$(backup); wait_run "$R" > /dev/null
call POST "/repositories/$RID/refresh" > /dev/null; sleep 5
before=$(repo_size)
for sn in $(call GET "/repositories/$RID/snapshots" | jq_ '" ".join(s["id"] for s in d[1:])'); do
  call DELETE "/repositories/$RID/snapshots/$sn" > /dev/null
done
R=$(call POST "/repositories/$RID/prune" | jq_ 'd["id"]'); st=$(wait_run "$R" 600)
after=$(repo_size)
[ "$st" = success ] && [ "$after" -lt $((before / 2)) ] && ok "prune: $before -> $after bytes" || bad "prune: $st $before -> $after"
next=$(date -d '+2 min' +'%M %H')
repo=$(call GET "/repositories/$RID")
body=$(echo "$repo" | python3 -c "import sys,json; r=json.load(sys.stdin); print(json.dumps({'name':r['name'],'options':r['options'],'pruneCron':'','checkCron':'$next * * *','checkReadPercent':10}))")
call PUT "/repositories/$RID" "$body" > /dev/null
echo "     check scheduled at ${next#* }:${next% *}"
found=
for _ in $(seq 1 200); do
  c=$(call GET "/runs?repositoryId=$RID&kind=check&limit=1" | jq_ 'd[0]["trigger"]+" "+d[0]["status"] if d else ""')
  case "$c" in "schedule success") found=1; break ;; esac
  sleep 2
done
[ -n "$found" ] && ok "scheduled check ran (read 10%)" || bad "scheduled check: $c"
call GET "/repositories/$RID" | jq_ '"     lastCheckStatus "+str(d.get("lastCheckStatus"))'

rm -f "$JAR"
echo "done: $fails failed"
