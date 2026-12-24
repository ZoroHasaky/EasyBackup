#!/usr/bin/env bash
# 源文件检查的预览、覆盖源文件的验收（docs/05 §14.12）：在 fn 上运行。bash m7b-check.sh <实例目录> <端口> <管理员密码>
# 实例由 deploy.sh <实例目录> <端口> m7 部署并初始化过：/sources/m7 只读挂载，/sources/m7rw 可写。
#
#   1. 预览：源目录里现在的是坏的内容，快照里的是好的；类型、内联/附件、CSP sandbox、Range；没有报告的路径 400
#   2. 只读挂载的源目录：覆盖返回 409 sources_read_only，源文件没变
#   3. 可写的源目录：恢复出来的文件可以预览；覆盖后内容是好的，属主、权限、修改时间不变，坏的那份留成 .replaced；
#      不能覆盖第二次；检查之后改过的源文件不覆盖
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
PASS="${3:?管理员密码}"
export DOCKER_CONFIG=/vol1/1000/.docker
NAME="easybackup-$(basename "$W")"
API="http://127.0.0.1:$PORT/api/v1"
JAR="$(mktemp)"
U=$(date +%H%M%S)
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
code() { curl -s -o /dev/null -w '%{http_code}' -b "$JAR" "$API$1"; }
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
urlq() { python3 -c "import sys,urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=''))" "$1"; }
wait_run() {
  for _ in $(seq 1 600); do
    st=$(call GET "/runs/$1" | jq_ 'd.get("status","")' 2>/dev/null)
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
backup() { wait_run "$(call POST "/plans/$1/run" | jq_ 'd["runs"][0]["id"]')"; }
scrub() { wait_run "$(call POST "/plans/$1/scrub" | jq_ 'd["id"]')"; }
corrupt() {
  m=$(stat -c %y "$1")
  python3 - "$1" <<'PY'
import sys
with open(sys.argv[1], 'r+b') as f:
    f.seek(0, 2); n = f.tell(); f.seek(n // 2); b = f.read(1); f.seek(n // 2); f.write(bytes([b[0] ^ 0xff]))
PY
  touch -d "$m" "$1"
}
sha() { sha256sum | cut -d' ' -f1; }

call POST /auth/login "{\"username\":\"admin\",\"password\":\"$PASS\"}" > /dev/null
SID=$(call POST /storages "{\"name\":\"m7b-s3-$U\",\"type\":\"s3\",\"s3\":{\"preset\":\"minio\",\"endpoint\":\"http://eb-s3:9000\",\"bucket\":\"eb-test\",\"accessKey\":\"eb-test-key\"},\"secretKey\":\"eb-test-secret-123\"}" | jq_ 'd["id"]')
PW=$(call GET /repositories/password | jq_ 'd["password"]')
RID=$(call POST /repositories "{\"name\":\"m7b-$U\",\"storageId\":\"$SID\",\"path\":\"m7b/$U\",\"password\":\"$PW\",\"selftest\":false}" | jq_ 'd["repository"]["id"]')

# 两个源目录各一个任务：只读的 m7/b-<U>，可写的 m7rw/<U>
RO="$W/sources/m7/b-$U"
RW="$W/sources/m7rw/$U"
mkdir -p "$RO" "$RW"
for dir in "$RO" "$RW"; do
  head -c 300K /dev/urandom > "$dir/photo.jpg"
  head -c 100K /dev/urandom > "$dir/raw.cr2"
  printf 'hello\n' > "$dir/note.txt"
done
plan() { call POST /plans "{\"name\":\"$1\",\"sources\":[\"$2\"],\"targets\":[\"$RID\"]}" | jq_ 'd["id"]'; }
PRO=$(plan "m7b-ro-$U" "m7/b-$U")
PRW=$(plan "m7b-rw-$U" "m7rw/$U")
for p in "$PRO" "$PRW"; do st=$(backup "$p"); [ "$st" = success ] || bad "备份 $p $st"; done
good=$(sha < "$RW/photo.jpg")
corrupt "$RO/photo.jpg"
corrupt "$RW/photo.jpg"
corrupt "$RW/raw.cr2"
bad_sum=$(sha < "$RW/photo.jpg")
mtime0=$(stat -c %y "$RW/photo.jpg")
for p in "$PRO" "$PRW"; do st=$(scrub "$p"); [ "$st" = warning ] || bad "检查 $p $st"; done
n=$(call GET "/plans/$PRW" | jq_ 'd["lastScrub"]["summary"]["suspectCount"]')
[ "$n" = 2 ] && ok "可写目录的检查报告 2 个文件" || bad "可写目录的检查报告 $n 个"

# ---- 1. 预览 ----
F="/sources/m7rw/$U/photo.jpg"
Q="path=$(urlq "$F")"
H=$(mktemp)
cur=$(curl -s -D "$H" -b "$JAR" "$API/plans/$PRW/scrub/file?$Q&version=current" | sha)
grep -qi '^content-type: image/jpeg' "$H" && grep -qi '^content-disposition: inline' "$H" && grep -qi '^content-security-policy: sandbox' "$H" &&
  [ "$cur" = "$bad_sum" ] && ok "预览源目录里现在的：坏的内容，image/jpeg 内联，CSP sandbox" || bad "预览现在的：$(tr -d '\r' < "$H" | tr '\n' ' ')"
base=$(curl -s -D "$H" -b "$JAR" "$API/plans/$PRW/scrub/file?$Q&version=baseline" | sha)
[ "$base" = "$good" ] && ok "预览快照里的：好的内容" || bad "预览快照里的不是好的内容：$(head -c 300 "$H")"
rc=$(curl -s -o /dev/null -w '%{http_code} %{size_download}' -H 'Range: bytes=0-99' -b "$JAR" "$API/plans/$PRW/scrub/file?$Q")
[ "$rc" = "206 100" ] && ok "预览支持 Range" || bad "Range：$rc"
curl -s -D "$H" -o /dev/null -b "$JAR" "$API/plans/$PRW/scrub/file?path=$(urlq "/sources/m7rw/$U/raw.cr2")"
grep -qi '^content-disposition: attachment' "$H" && grep -qi '^content-type: application/octet-stream' "$H" && ok "CR2 作为附件下载" || bad "CR2：$(tr -d '\r' < "$H" | tr '\n' ' ')"
for x in "/sources/m7rw/$U/note.txt" "/etc/passwd" "/sources/m7rw/$U/../$U/photo.jpg"; do
  c=$(code "/plans/$PRW/scrub/file?path=$(urlq "$x")")
  [ "$c" = 400 ] || bad "没有报告的 $x 返回 $c"
done
ok "没有报告的路径一律 400"
curl -s -o /dev/null -w '%{http_code}' "$API/plans/$PRW/scrub/file?$Q" | grep -q 401 && ok "没有登录 401" || bad "没有登录能预览"

# ---- 2. 只读挂载：覆盖被拒绝 ----
RR=$(call POST "/plans/$PRO/scrub/restore" '{}' | jq_ 'd["id"]')
[ "$(wait_run "$RR")" = success ] || bad "只读目录的恢复失败"
before=$(sha < "$RO/photo.jpg")
resp=$(call POST "/runs/$RR/replace" '{}')
echo "$resp" | grep -q sources_read_only && [ "$(sha < "$RO/photo.jpg")" = "$before" ] && ok "只读挂载的源目录不能覆盖（sources_read_only），源文件没变" || bad "只读：$resp"

# ---- 3. 可写目录：预览恢复出来的、覆盖 ----
RR=$(call POST "/plans/$PRW/scrub/restore" "{\"files\":[\"$F\"]}" | jq_ 'd["id"]')
[ "$(wait_run "$RR")" = success ] || bad "可写目录的恢复失败"
rp=$(curl -s -b "$JAR" "$API/runs/$RR/file?$Q" | sha)
[ "$rp" = "$good" ] && ok "预览恢复出来的文件：好的内容" || bad "恢复出来的不是好的内容"
c=$(code "/runs/$RR/file?path=$(urlq "/sources/m7rw/$U/raw.cr2")")
[ "$c" = 400 ] && ok "这次没有恢复的文件不能预览（400）" || bad "没恢复的文件返回 $c"
# 检查之后改过（修改时间变了）：不覆盖
touch -d '+1 sec' "$RW/photo.jpg"
resp=$(call POST "/runs/$RR/replace" '{}')
echo "$resp" | grep -q source_changed && ok "检查之后改过的源文件不覆盖（source_changed）" || bad "改过的：$resp"
touch -d "$mtime0" "$RW/photo.jpg"
# 换一个属主和权限（在容器里改，宿主机的用户没有权限），看覆盖后保持不变；不改大小和修改时间
d "exec $NAME sh -c 'chown 1234:1234 /sources/m7rw/$U/photo.jpg && chmod 640 /sources/m7rw/$U/photo.jpg'"
owner0=$(stat -c '%u:%g %a' "$RW/photo.jpg")
X=$(call POST "/runs/$RR/replace" '{}' | jq_ 'd["id"]')
st=$(wait_run "$X")
sum=$(call GET "/runs/$X" | jq_ 'd["summary"]')
target=$(call GET "/runs/$RR" | jq_ 'd["summary"]["target"]')
if [ "$st" = success ]; then
  [ "$(d "exec $NAME sha256sum /sources/m7rw/$U/photo.jpg" | cut -d' ' -f1)" = "$good" ] && ok "覆盖后源文件是好的内容" || bad "覆盖后不是好的内容"
  owner1=$(stat -c '%u:%g %a' "$RW/photo.jpg")
  [ "$owner1" = "$owner0" ] && ok "属主和权限不变（$owner1）" || bad "属主和权限 $owner0 → $owner1"
  [ "$(stat -c %y "$RW/photo.jpg")" = "$mtime0" ] && ok "修改时间不变" || bad "修改时间 $mtime0 → $(stat -c %y "$RW/photo.jpg")"
  copy=$(d "exec $NAME sha256sum '$target$F.replaced'" | cut -d' ' -f1)
  [ "$copy" = "$bad_sum" ] && ok "坏的那份留在 $target$F.replaced" || bad "副本 $copy"
  ls -a "$RW" | grep -q easybackup-replace && bad "源目录里留下了临时文件" || ok "源目录里没有留下临时文件"
else
  bad "覆盖 $st：$sum"
fi
resp=$(call POST "/runs/$RR/replace" '{}')
echo "$resp" | grep -q already_replaced && ok "不能覆盖第二次（already_replaced）" || bad "第二次：$resp"
# 换回好的内容后再检查：只剩 raw.cr2
st=$(scrub "$PRW")
paths=$(call GET "/plans/$PRW" | jq_ '",".join(x["path"] for x in d["lastScrub"]["summary"]["suspects"])')
[ "$paths" = "/sources/m7rw/$U/raw.cr2" ] && ok "覆盖之后再检查，只剩没覆盖的 raw.cr2" || bad "再检查：$st $paths"

d "exec $NAME rm -rf /restore/m7b-*" 2>/dev/null
echo "summary: $fails failed"
exit $fails
