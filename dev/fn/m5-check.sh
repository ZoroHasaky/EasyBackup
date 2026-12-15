#!/usr/bin/env bash
# M5 验收（docs/05 §8）：在 fn 上运行。bash m5-check.sh <实例目录> <端口> <管理员密码>
# 实例由 deploy.sh <实例目录> <端口> m5 部署并初始化过（S3、WebDAV 测试端点和 OpenList，test/m5.yaml）。
#   1. rclone 类型：粘贴一段指向测试端点的 webdav 配置，自检、备份、恢复通过；包装类型、多段配置被拒绝并说明原因
#   2. OpenList：经它的接口加一个本地存储，建一个只有 WebDAV 和文件写权限的用户；
#      EasyBackup 用 openlist 类型经 /dav 完成自检、备份、恢复、清理
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
PASS="${3:?管理员密码}"
export DOCKER_CONFIG=/vol1/1000/.docker
NAME="easybackup-$(basename "$W")"
OL="openlist-m5"
API="http://127.0.0.1:$PORT/api/v1"
JAR="$(mktemp)"
U=$(date +%H%M%S)
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
wait_run() {
  for _ in $(seq 1 "${2:-300}"); do
    st=$(call GET "/runs/$1" | jq_ 'd.get("status","")' 2>/dev/null)
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
run_err() { call GET "/runs/$1" | jq_ '(d.get("error") or "")[:300]'; }
# 在 EasyBackup 的容器里访问 OpenList（它们在同一个 compose 网络里，OpenList 没有映射端口）
olcall() { # olcall METHOD PATH [JSON] [TOKEN]
  d "exec $NAME wget -q -O - --header 'Content-Type: application/json' ${4:+--header 'Authorization: $4'} ${3:+--post-data '$3'} http://openlist:5244$2" 2>&1
}

call POST /auth/login "{\"username\":\"admin\",\"password\":\"$PASS\"}" > /dev/null
mkdir -p "$W/sources/photos/m5" && head -c 300000 /dev/urandom > "$W/sources/photos/m5/a-$U.bin" && echo "m5 $U" > "$W/sources/photos/m5/note.txt"

# 新建仓库、备份、恢复、比对，可选清理。check_flow 存储ID 名称
check_flow() {
  local sid="$1" label="$2" pw rid st r pid snap target diffout
  pw=$(call GET /repositories/password | jq_ 'd["password"]')
  local created
  created=$(call POST /repositories "{\"name\":\"$label-$U\",\"storageId\":\"$sid\",\"path\":\"m5-$U\",\"password\":\"$pw\",\"selftest\":true}")
  rid=$(echo "$created" | jq_ 'd["repository"]["id"]' 2>/dev/null)
  if [ -z "$rid" ]; then bad "$label: create repository: $(echo "$created" | head -c 300)"; return; fi
  local selftest
  selftest=$(echo "$created" | jq_ 'd.get("selftestRunId") or ""')
  if [ -n "$selftest" ]; then
    st=$(wait_run "$selftest")
    [ "$st" = success ] && ok "$label: selftest" || bad "$label: selftest $st $(run_err "$selftest")"
  fi
  pid=$(call POST /plans "{\"name\":\"$label-$U\",\"sources\":[\"photos\"],\"targets\":[\"$rid\"]}" | jq_ 'd["id"]')
  r=$(call POST "/plans/$pid/run" | jq_ 'd["runs"][0]["id"]'); st=$(wait_run "$r")
  [ "$st" = success ] && ok "$label: backup" || { bad "$label: backup $st $(run_err "$r")"; return; }
  snap=$(call GET "/runs/$r" | jq_ 'd["snapshotId"]')
  call POST "/repositories/$rid/refresh" > /dev/null; sleep 3
  r=$(call POST "/repositories/$rid/snapshots/$snap/restore" '{"target":"new","verify":true}' | jq_ 'd["id"]'); st=$(wait_run "$r")
  target=$(call GET "/runs/$r" | jq_ 'd["summary"].get("target","")')
  diffout=$(d "exec $NAME diff -r /sources/photos $target/sources/photos" 2>&1)
  [ "$st" = success ] && [ -z "$diffout" ] && ok "$label: restore and diff -r identical" || bad "$label: restore $st $(run_err "$r") $diffout"
  if [ "${3:-}" = prune ]; then
    # 再备份一次，删掉旧快照后清理
    echo "again $U" >> "$W/sources/photos/m5/note.txt"
    r=$(call POST "/plans/$pid/run" | jq_ 'd["runs"][0]["id"]'); wait_run "$r" > /dev/null
    call DELETE "/repositories/$rid/snapshots/$snap" > /dev/null
    r=$(call POST "/repositories/$rid/prune" | jq_ 'd["id"]'); st=$(wait_run "$r" 600)
    [ "$st" = success ] && ok "$label: prune" || bad "$label: prune $st $(run_err "$r")"
    r=$(call POST "/repositories/$rid/check" | jq_ 'd["id"]'); st=$(wait_run "$r" 600)
    [ "$st" = success ] && ok "$label: check after prune" || bad "$label: check $st $(run_err "$r")"
  fi
  call PUT "/plans/$pid/enabled" '{"enabled":false}' > /dev/null
}

# 1. rclone 类型
for bad_conf in '[c]\ntype = crypt\nremote = dav:x\npassword = x\n' '[a]\ntype = webdav\nurl = x\n[b]\ntype = webdav\nurl = y\n'; do
  res=$(call POST /storages "{\"name\":\"bad-$U\",\"type\":\"rclone\",\"rcloneConfig\":\"$bad_conf\"}")
  msg=$(echo "$res" | jq_ 'd.get("error",{}).get("message","")')
  case "$msg" in *wrapper* | *"more than one"*) ok "rclone: rejected ($msg)" ;; *) bad "rclone: not rejected: $res" ;; esac
done
obs=$(d "exec $NAME rclone obscure eb-dav-pass-123")
conf="[mydav]\ntype = webdav\nurl = http://eb-dav:8080\nvendor = other\nuser = eb-dav\npass = $obs\n"
SID=$(call POST /storages "{\"name\":\"rclone-$U\",\"type\":\"rclone\",\"basePath\":\"m5\",\"rcloneConfig\":\"$conf\"}" | jq_ 'd["id"]')
[ -n "$SID" ] && ok "rclone: storage saved ($(call GET "/storages/$SID" | jq_ 'd["summary"]'))" || bad "rclone: storage"
t=$(call POST "/storages/$SID/test" | jq_ 'd["ok"]')
[ "$t" = True ] && ok "rclone: test connection" || bad "rclone: test $t"
call GET "/storages/$SID" | grep -q "$obs" && bad "rclone: config returned by the API" || ok "rclone: config not in the API response"
check_flow "$SID" rclone

# 2. OpenList：本地存储、专用用户
OLPASS=eb-openlist-pass-123
for _ in $(seq 1 30); do olcall GET /ping > /dev/null 2>&1 && break; sleep 1; done
TOKEN=$(olcall POST /api/auth/login "{\"username\":\"admin\",\"password\":\"$OLPASS\"}" | jq_ 'd["data"]["token"]')
[ -n "$TOKEN" ] && ok "openlist: admin login" || bad "openlist: admin login"
d "exec $OL mkdir -p /srv/local/backup" > /dev/null 2>&1
res=$(olcall POST /api/admin/storage/create "{\"mount_path\":\"/local-$U\",\"driver\":\"Local\",\"order\":0,\"addition\":\"{\\\"root_folder_path\\\":\\\"/srv/local\\\"}\"}" "$TOKEN")
echo "$res" | grep -q '"code":200' && ok "openlist: local storage mounted at /local-$U" || bad "openlist: create storage: $res"
# 权限位：3 写入、4 重命名、5 移动、6 复制、7 删除、8 WebDAV 读取、9 WebDAV 管理
res=$(olcall POST /api/admin/user/create "{\"username\":\"eb-$U\",\"password\":\"eb-user-pass-$U\",\"base_path\":\"/\",\"role\":0,\"permission\":1016,\"disabled\":false}" "$TOKEN")
echo "$res" | grep -q '"code":200' && ok "openlist: user with WebDAV and file permissions" || bad "openlist: create user: $res"
OSID=$(call POST /storages "{\"name\":\"openlist-$U\",\"type\":\"openlist\",\"basePath\":\"local-$U/backup\",\"webdav\":{\"user\":\"eb-$U\"},\"password\":\"eb-user-pass-$U\"}" | jq_ 'd["id"]')
url=$(call GET "/storages/$OSID" | jq_ 'd["webdav"]["url"]')
[ "$url" = "http://openlist:5244/dav" ] && ok "openlist: default address $url" || bad "openlist: url $url"
t=$(call POST "/storages/$OSID/test" | jq_ 'd["ok"], d["message"][:200]')
case "$t" in True*) ok "openlist: test connection" ;; *) bad "openlist: test $t" ;; esac
probe=$(call POST /repositories/probe "{\"storageId\":\"$OSID\",\"path\":\"probe-$U\",\"password\":\"x-very-long-password-123\"}" | jq_ 'str(d["defaults"])')
echo "$probe" | grep -q "'connections': 2" && echo "$probe" | grep -q "'packSizeMiB': 64" && ok "openlist: conservative defaults $probe" || bad "openlist: defaults $probe"
check_flow "$OSID" openlist prune
n=$(d "exec $OL sh -c 'find /srv/local/backup -type f | wc -l'")
[ "${n:-0}" -gt 0 ] && ok "openlist: repository files on the local driver ($n files)" || bad "openlist: no files on the local driver"

rm -f "$JAR"
echo "done: $fails failed"
