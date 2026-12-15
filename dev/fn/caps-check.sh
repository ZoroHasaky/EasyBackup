#!/usr/bin/env bash
# M3-5（docs/05 §6）：把 compose 里 cap_add 的各项逐个去掉，看缺了哪一项时哪一步失败，据此确定最终取值。
# 在 fn 上运行：bash caps-check.sh <实例目录> <端口> <管理员密码>
# 实例由 deploy.sh <实例目录> <端口> m3 部署并初始化过，m3-check.sh 已经跑过（有存储、仓库、任务 m3）。
# 每一轮用 compose.local.yaml 覆盖 cap_add，重建容器，然后：
#   读：备份 /sources/m3（里面有属主 1234、权限 0600 和 0700 的文件和目录）
#   写：把快照恢复到 /restore 下的新目录，比对属主和权限
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
PASS="${3:?管理员密码}"
export DOCKER_CONFIG=/vol1/1000/.docker
NAME="easybackup-$(basename "$W")"
API="http://127.0.0.1:$PORT/api/v1"
JAR="$(mktemp)"
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
wait_run() {
  local st
  for _ in $(seq 1 300); do
    st=$(call GET "/runs/$1" | jq_ 'd.get("status","")' 2>/dev/null)
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
dc() { sg docker -c "cd '$W/src/deploy' && docker compose -p '$NAME' -f compose.yaml -f compose.override.yaml -f test/compose.yaml -f '$W/compose.local.yaml' $*"; }

ALL="CHOWN DAC_OVERRIDE DAC_READ_SEARCH FOWNER"
for drop in ${DROPS:-none $ALL all}; do
  caps=""
  for c in $ALL; do [ "$c" = "$drop" ] || caps="$caps $c"; done
  [ "$drop" = all ] && caps=""
  list=$(echo $caps | sed 's/ /, /g')
  # cap_add 的覆盖：compose 的合并是追加，所以先清空再列出（!override 需要 compose 2.24+）
  cat > "$W/compose.local.yaml" <<EOF
services:
  easybackup:
    cap_add: !override [${list}]
EOF
  dc "up -d" > /dev/null 2>&1
  h=
  for _ in $(seq 1 60); do
    h=$(d "inspect -f '{{.State.Health.Status}}' $NAME" 2>/dev/null)
    [ "$h" = healthy ] && break
    sleep 1
  done
  if [ "$h" != healthy ]; then
    echo "drop=$drop caps=[$list] | does not start: $(d "logs --tail 1 $NAME" 2>&1 | cut -c1-160)"
    continue
  fi
  eff=$(d "exec $NAME sh -c 'grep CapEff /proc/1/status'" | awk '{print $2}')
  call POST /auth/login "{\"username\":\"admin\",\"password\":\"$PASS\"}" > /dev/null
  PID=$(call GET /plans | jq_ '[p["id"] for p in d if p["name"].startswith("m3-")][-1]')
  RID=$(call GET "/plans/$PID" | jq_ 'd["targets"][0]["repositoryId"]')
  R=$(call POST "/plans/$PID/run" | jq_ 'd["runs"][0]["id"]')
  st=$(wait_run "$R")
  rec=$(call GET "/runs/$R")
  warn=$(echo "$rec" | jq_ 'd["summary"].get("fileErrors",0)')
  err=$(echo "$rec" | jq_ '(d.get("error") or "")[:120]')
  SNAP=$(echo "$rec" | jq_ 'd.get("snapshotId","")')
  rst="-"; owners="-"
  if [ -n "$SNAP" ]; then
    call POST "/repositories/$RID/refresh" > /dev/null; sleep 3
    R2=$(call POST "/repositories/$RID/snapshots/$SNAP/restore" '{"target":"new"}' | jq_ 'd["id"]')
    rst=$(wait_run "$R2")
    T=$(call GET "/runs/$R2" | jq_ 'd["summary"]["target"]')
    rerr=$(call GET "/runs/$R2" | jq_ '(d.get("error") or "")[:120]')
    owners=$(d "exec $NAME sh -c 'stat -c \"%u:%g %a\" $T/sources/m3/docs/user.txt $T/sources/m3/private $T/sources/m3/private/key.txt 2>&1'" | tr '\n' ' ')
    [ -n "$rerr" ] && rst="$rst ($rerr)"
  fi
  echo "drop=$drop caps=[$list] CapEff=$eff | backup=$st warnings=$warn ${err:+err=$err} | restore=$rst | owners=$owners"
done
# 恢复成 compose.yaml 里的取值
rm -f "$W/compose.local.yaml"
dc "up -d" > /dev/null 2>&1
rm -f "$JAR"
echo done
