#!/usr/bin/env bash
# M4 验收（docs/05 §7）：在 fn 上运行。bash m4-check.sh <实例目录> <端口> <管理员密码>
# 实例由 deploy.sh <实例目录> <端口> m4 部署并初始化过（带 S3 测试端点、Mailpit、回显服务）。
# 每一步的结果写到标准输出，以 ok / FAIL 开头；最后一行是汇总。
#
#   1. SMTP 渠道（指向 Mailpit）和自定义 Webhook（指向回显服务），发送测试都能收到
#   2. 把存储的密钥改错，备份失败，两个渠道都收到失败通知（一次运行一条，列出两个目标）
#   3. 改回后备份成功：默认规则下不发通知；勾选“成功”后能收到，内容里有快照 ID 和新增的数据量
#   4. 校验失败时发给系统设置里的渠道
#   5. 概览的数字与运行记录、仓库一致
set -uo pipefail
W="${1:?实例目录}"
PORT="${2:?端口}"
PASS="${3:?管理员密码}"
export DOCKER_CONFIG=/vol1/1000/.docker
NAME="easybackup-$(basename "$W")"
API="http://127.0.0.1:$PORT/api/v1"
MAIL="http://127.0.0.1:${EB_MAIL_PORT:-18825}/api/v1"
ECHO="http://127.0.0.1:${EB_ECHO_PORT:-18826}"
JAR="$(mktemp)"
U=$(date +%H%M%S)
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
wait_group() { # wait_group PLAN_ID GROUP_ID -> 整体状态
  for _ in $(seq 1 300); do
    st=$(call GET "/plans/$1" | jq_ '(d.get("lastRun") or {}).get("status","") if (d.get("lastRun") or {}).get("groupId")=="'"$2"'" else ""')
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
wait_run() {
  for _ in $(seq 1 300); do
    st=$(call GET "/runs/$1" | jq_ 'd.get("status","")' 2>/dev/null)
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}
mails() { curl -s "$MAIL/messages?limit=50" | jq_ 'd["total"]'; }
mail_last() { # 最新一封邮件的主题和正文
  id=$(curl -s "$MAIL/messages?limit=1" | jq_ 'd["messages"][0]["ID"]')
  curl -s "$MAIL/message/$id" | jq_ 'd["Subject"]+"\n"+d["Text"]'
}
hooks() { curl -s "$ECHO/requests" | wc -l; }
hook_last() { curl -s "$ECHO/requests" | tail -1 | jq_ 'json.loads(d["body"])["title"]+"\n"+json.loads(d["body"])["text"]'; }
# 通知在后台发出，等一会儿
settle() { sleep "${1:-5}"; }

call POST /auth/login "{\"username\":\"admin\",\"password\":\"$PASS\"}" > /dev/null

# 1. 渠道和发送测试
m0=$(mails); h0=$(hooks)
MCH=$(call POST /notify/channels "{\"name\":\"邮件-$U\",\"type\":\"smtp\",\"config\":{\"host\":\"eb-mail\",\"port\":1025,\"security\":\"none\",\"from\":\"EasyBackup <eb@example.com>\",\"to\":[\"me@example.com\"]}}" | jq_ 'd["id"]')
HCH=$(call POST /notify/channels "{\"name\":\"回显-$U\",\"type\":\"webhook\",\"secret\":{\"url\":\"http://eb-echo:8080/hook\",\"headers\":{\"Authorization\":\"Bearer echo-secret-$U\"}}}" | jq_ 'd["id"]')
r1=$(call POST "/notify/channels/$MCH/test" | jq_ 'd["ok"]')
r2=$(call POST "/notify/channels/$HCH/test" | jq_ 'd["ok"]')
settle 2
[ "$r1" = True ] && [ "$(mails)" -gt "$m0" ] && ok "SMTP test received by Mailpit: $(mail_last | head -1)" || bad "SMTP test: $r1 mails $(mails)"
auth=$(curl -s "$ECHO/requests" | tail -1 | jq_ 'd["headers"].get("Authorization",[""])[0]')
[ "$r2" = True ] && [ "$(hooks)" -gt "$h0" ] && [ "$auth" = "Bearer echo-secret-$U" ] && ok "webhook test received, with the custom header" || bad "webhook test: $r2 hooks $(hooks) auth $auth"
# 渠道的密钥不出现在响应里
call GET "/notify/channels/$HCH" | grep -q "echo-secret" && bad "secret header returned by the API" || ok "secret header not in the API response"

# 存储、两个仓库、任务（默认规则：通知警告和失败）
SID=$(call POST /storages "{\"name\":\"m4-s3-$U\",\"type\":\"s3\",\"s3\":{\"preset\":\"minio\",\"endpoint\":\"http://eb-s3:9000\",\"bucket\":\"eb-test\",\"accessKey\":\"eb-test-key\"},\"secretKey\":\"eb-test-secret-123\"}" | jq_ 'd["id"]')
mkrepo() {
  PW=$(call GET /repositories/password | jq_ 'd["password"]')
  call POST /repositories "{\"name\":\"$1-$U\",\"storageId\":\"$SID\",\"path\":\"m4/$U/$1\",\"password\":\"$PW\",\"selftest\":false}" | jq_ 'd["repository"]["id"]'
}
R1=$(mkrepo oss); R2=$(mkrepo copy)
# 源目录 photos 在容器里只读，从宿主机写入几个文件
mkdir -p "$W/sources/photos/m4" && head -c 200000 /dev/urandom > "$W/sources/photos/m4/a-$U.bin" && echo "m4 $U" > "$W/sources/photos/m4/note.txt"
PLAN=$(call POST /plans "{\"name\":\"m4-$U\",\"sources\":[\"photos\"],\"targets\":[\"$R1\",\"$R2\"],\"notify\":{\"channels\":[\"$MCH\",\"$HCH\"]}}")
PID=$(echo "$PLAN" | jq_ 'd["id"]')
ev=$(echo "$PLAN" | jq_ '",".join(d["notify"]["events"])')
[ "$ev" = "warning,failed" ] && ok "new plan notifies warning and failure by default" || bad "default events: $ev"
storage_secret() {
  call PUT "/storages/$SID" "{\"name\":\"m4-s3-$U\",\"type\":\"s3\",\"s3\":{\"preset\":\"minio\",\"endpoint\":\"http://eb-s3:9000\",\"bucket\":\"eb-test\",\"accessKey\":\"eb-test-key\"},\"secretKey\":\"$1\"}" > /dev/null
}
run_plan() { G=$(call POST "/plans/$PID/run" | jq_ 'd["groupId"]'); wait_group "$PID" "$G"; }

# 2. 密钥改错：失败，两个渠道各收到一条，列出两个目标
storage_secret wrong-secret
m0=$(mails); h0=$(hooks)
st=$(run_plan); settle
nm=$(( $(mails) - m0 )); nh=$(( $(hooks) - h0 ))
mtext=$(mail_last); htext=$(hook_last)
if [ "$st" = failed ] && [ "$nm" = 1 ] && [ "$nh" = 1 ] && echo "$htext" | grep -q "备份失败" && echo "$htext" | grep -q "oss-$U：失败" && echo "$htext" | grep -q "copy-$U：失败" && echo "$mtext" | grep -q "备份失败"; then
  ok "failure notified once per channel, both targets listed"
else
  bad "failure: status $st mails +$nm hooks +$nh"
fi
echo "$htext" | sed 's/^/     /' | head -12

# 3. 改回：成功，默认规则不通知；勾选“成功”后通知，带快照 ID 和新增数据量
storage_secret eb-test-secret-123
m0=$(mails); h0=$(hooks)
st=$(run_plan); settle
[ "$st" = success ] && [ "$(mails)" = "$m0" ] && [ "$(hooks)" = "$h0" ] && ok "success not notified under the default rule" || bad "success default: $st mails $(mails)/$m0 hooks $(hooks)/$h0"
body=$(call GET "/plans/$PID" | python3 -c "
import sys,json; p=json.load(sys.stdin)
print(json.dumps({'name':p['name'],'sources':p['sources'],'targets':[t['repositoryId'] for t in p['targets']],'cron':p['cron'],'retention':p['retention'],
  'notify':{'channels':p['notify']['channels'],'events':['success','warning','failed']}}))")
call PUT "/plans/$PID" "$body" > /dev/null
head -c 100000 /dev/urandom > "$W/sources/photos/m4/b-$U.bin"
m0=$(mails); h0=$(hooks)
st=$(run_plan); settle
htext=$(hook_last)
snap=$(call GET "/runs?planId=$PID&limit=1" | jq_ 'd[0]["snapshotId"][:8]')
if [ "$st" = success ] && [ "$(( $(mails) - m0 ))" = 1 ] && [ "$(( $(hooks) - h0 ))" = 1 ] && echo "$htext" | grep -q "快照 $snap" && echo "$htext" | grep -q "新增数据"; then
  ok "success notified after ticking it: snapshot $snap and data added in the message"
else
  bad "success ticked: $st, snapshot $snap"
fi
echo "$htext" | sed 's/^/     /' | head -12

# 4. 校验失败：发给系统设置里的渠道。删掉仓库里的一个数据包，让校验发现问题
set_body=$(call GET /settings | python3 -c "
import sys,json; s=json.load(sys.stdin); s['maintenanceChannels']=['$HCH']; print(json.dumps(s))")
call PUT /settings "$set_body" > /dev/null
d "exec ${NAME}-eb-s3-1 sh -c 'f=\$(find /srv/s3/eb-test/m4/$U/oss/data -type f | head -1); rm -f \"\$f\"'"
# rclone serve s3 的 VFS 缓存还记得删掉的文件，读它时返回 unexpected EOF 而不是“不存在”，restic 会一直重试。重启端点让缓存失效
d "restart ${NAME}-eb-s3-1" > /dev/null
for _ in $(seq 1 30); do [ "$(d "inspect -f '{{.State.Health.Status}}' ${NAME}-eb-s3-1")" = healthy ] && break; sleep 1; done
h0=$(hooks)
R=$(call POST "/repositories/$R1/check" | jq_ 'd["id"]'); st=$(wait_run "$R"); settle
htext=$(hook_last)
[ "$st" = failed ] && [ "$(( $(hooks) - h0 ))" = 1 ] && echo "$htext" | grep -q "仓库校验失败" && ok "check failure notified to the maintenance channel" || bad "check failure: $st hooks +$(( $(hooks) - h0 ))"

# 5. 概览的数字与运行记录、仓库一致
o=$(call GET /overview)
runs=$(call GET "/runs?limit=200")
last24=$(echo "$runs" | python3 -c "
import sys,json,datetime as dt; rs=json.load(sys.stdin); now=dt.datetime.now(dt.timezone.utc)
c={'success':0,'warning':0,'failed':0}
for r in rs:
  f=r.get('finishedAt')
  if f and (now-dt.datetime.fromisoformat(f.replace('Z','+00:00'))).total_seconds()<86400 and r['status'] in c: c[r['status']]+=1
print(c['success'],c['warning'],c['failed'])")
ov=$(echo "$o" | jq_ '" ".join(str(d["last24h"][k]) for k in ["success","warning","failed"])')
size=$(call GET /repositories | jq_ 'sum((r.get("stats") or {}).get("totalSize",0) for r in d)')
osize=$(echo "$o" | jq_ 'd["totalSize"]')
alerts=$(echo "$o" | jq_ '",".join(sorted(set(a["kind"] for a in d["alerts"])))')
[ "$ov" = "$last24" ] && [ "$size" = "$osize" ] && ok "overview: last 24h $ov, total size $osize, alerts $alerts" || bad "overview: $ov vs $last24, size $osize vs $size"
echo "$alerts" | grep -q check_failed && ok "overview lists the failed check" || bad "overview alerts: $alerts"

rm -f "$JAR"
echo "done: $fails failed"
