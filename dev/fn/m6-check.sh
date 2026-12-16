#!/usr/bin/env bash
# M6 验收（docs/05 §9）：在 fn 上运行，全程不需要交互。bash m6-check.sh
#   1. 只照 README：在全新的目录里放随版本发布的 docker-compose.yml（镜像换成本机构建的 easybackup:local），
#      加一个要备份的目录，docker compose up -d，初始化、添加存储、新建仓库、第一次备份
#   2. API 令牌：生成令牌，按 docs/user/API.md 的例子触发一次备份、等它结束、查到结果；吊销后失效
#   3. 安全检查（docs/05 §9.1）：响应头、路径校验、日志和数据库里搜不到测试用的密码和令牌
#   4. 灾难恢复演练（M6-5）：下载恢复凭据，删掉整个容器、/data 和 /cache，
#      只凭恢复凭据和官方发布页的原版 restic 把数据恢复出来，与源目录 diff -r 一致
# S3 端点用 deploy/test/compose.yaml 里的 eb-s3（同一个镜像里的 rclone serve s3），放在一个单独的网络里。
set -uo pipefail
CI=/vol1/1000/easybackup-ci
W=$CI/m6
PORT=18811
export DOCKER_CONFIG=/vol1/1000/.docker
API="http://127.0.0.1:$PORT/api/v1"
JAR="$(mktemp)"
PASS="m6-admin-pass-$(date +%s)"
fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
d() { sg docker -c "docker $*"; }
call() { curl -s -b "$JAR" -c "$JAR" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$API$2"; }
wait_run() {
  for _ in $(seq 1 "${2:-300}"); do
    st=$(call GET "/runs/$1" | jq -r '.status // ""')
    case "$st" in queued | running | "") sleep 1 ;; *) echo "$st"; return ;; esac
  done
  echo timeout
}

# ── 准备：清掉上次的，建全新的目录 ─────────────────────────
dc() { sg docker -c "cd '$W' && docker compose -p eb-m6 $*"; }
[ -f "$W/docker-compose.yml" ] && dc "down -v" > /dev/null 2>&1
d "rm -f eb-m6-s3" > /dev/null 2>&1
sudo -n true 2>/dev/null && SUDO=sudo || SUDO=
# 上次的 data 目录里是 root 的文件，用容器删
[ -d "$W" ] && d "run --rm -v '$W':/w --entrypoint sh easybackup:local -c 'rm -rf /w/*'" > /dev/null 2>&1
rm -rf "$W"; mkdir -p "$W/photos/2024"
tar -xzf "$CI/easybackup-src.tar.gz" -C "$W" deploy/release/docker-compose.yml docs/user/API.md
mv "$W/deploy/release/docker-compose.yml" "$W/docker-compose.yml"; rm -rf "$W/deploy"
for i in 1 2 3; do head -c $((200000 * i)) /dev/urandom > "$W/photos/2024/img-$i.jpg"; done
echo "家里的照片" > "$W/photos/说明.txt"
ln -s /etc/passwd "$W/photos/outside-link"

# README 第 2 步：在 volumes 里加要备份的目录；镜像改成本机构建的（还没有发布到 GHCR）
sed -i "s|image: ghcr.io/zorohasaky/easybackup:latest|image: easybackup:local|; \
s|      # - /volume1/photos:/sources/photos:ro|      - $W/photos:/sources/photos:ro|; \
s|\"8810:8810\"|\"$PORT:8810\"|; s|container_name: easybackup$|container_name: eb-m6|" "$W/docker-compose.yml"
grep -q "$W/photos:/sources/photos:ro" "$W/docker-compose.yml" && ok "readme: compose edited as the README says" || bad "readme: compose edit"
# S3 测试端点和 EasyBackup 在同一个网络里
cat > "$W/compose.s3.yaml" <<'EOF'
services:
  eb-s3:
    image: easybackup:local
    container_name: eb-m6-s3
    entrypoint: ["sh", "-c"]
    command: ["mkdir -p /srv/s3/eb-test && exec rclone serve s3 /srv/s3 --addr :9000 --auth-key eb-test-key,eb-test-secret-123 --force-path-style --vfs-cache-mode writes --config /dev/null"]
EOF

# README 第 3 步
dc "-f docker-compose.yml -f compose.s3.yaml up -d" > "$W/up.log" 2>&1 && ok "readme: docker compose up -d" || { bad "compose up: $(tail -3 "$W/up.log")"; exit 1; }
for _ in $(seq 1 60); do curl -fs "$API/system/info" > /dev/null && break; sleep 1; done
h=
for _ in $(seq 1 90); do h=$(d "inspect -f '{{.State.Health.Status}}' eb-m6"); [ "$h" = healthy ] && break; sleep 1; done
[ "$h" = healthy ] && ok "readme: container healthy" || bad "health $h"

# README 第 4 步：初始化码，创建管理员
CODE=$(d "exec eb-m6 easybackup setup-code" | tr -d '\r\n ')
res=$(call POST /setup "{\"setupCode\":\"$CODE\",\"username\":\"admin\",\"password\":\"$PASS\",\"instanceName\":\"M6\"}")
echo "$res" | jq -e '.username == "admin"' > /dev/null && ok "readme: setup with the setup code" || bad "setup: $res"
call GET /system/status | jq -e '.sources | map(.name) == ["photos"] and .[0].readOnly' > /dev/null \
  && ok "readme: /sources/photos mounted read-only" || bad "sources: $(call GET /system/status | jq -c .sources)"

# README 第 5、6 步：存储、仓库（自检）
SID=$(call POST /storages '{"name":"s3","type":"s3","s3":{"preset":"minio","endpoint":"http://eb-s3:9000","bucket":"eb-test","accessKey":"eb-test-key"},"secretKey":"eb-test-secret-123"}' | jq -r .id)
[ "$(call POST "/storages/$SID/test" | jq -r .ok)" = true ] && ok "readme: storage test connection" || bad "storage test"
RPW=$(call GET /repositories/password | jq -r .password)
created=$(call POST /repositories "{\"name\":\"photos-s3\",\"storageId\":\"$SID\",\"path\":\"m6/photos\",\"password\":\"$RPW\",\"selftest\":true}")
RID=$(echo "$created" | jq -r .repository.id)
st=$(wait_run "$(echo "$created" | jq -r .selftestRunId)")
[ "$st" = success ] && ok "readme: repository created, selftest $st" || bad "repository: $st $(echo "$created" | head -c 300)"

# README 第 7 步：恢复凭据（要再输一次密码）
curl -s -b "$JAR" -X POST -H 'Content-Type: application/json' -d "{\"password\":\"$PASS\"}" -o "$W/kit.txt" "$API/repositories/$RID/recovery-kit"
grep -q "^仓库密码：$RPW" "$W/kit.txt" && ok "readme: recovery kit downloaded" || bad "kit: $(head -c 200 "$W/kit.txt")"

# README 第 8 步：备份任务，立即运行
PID=$(call POST /plans "{\"name\":\"照片\",\"sources\":[\"photos\"],\"targets\":[\"$RID\"],\"retention\":{\"keepLast\":5}}" | jq -r .id)
r=$(call POST "/plans/$PID/run" | jq -r '.runs[0].id'); st=$(wait_run "$r")
[ "$st" = success ] && ok "readme: first backup $st" || bad "first backup: $st $(call GET "/runs/$r" | jq -r .error)"

# ── 2. API 令牌 ───────────────────────────────────────────
created=$(call POST /tokens '{"name":"m6 脚本"}')
TOKEN=$(echo "$created" | jq -r .token); TID=$(echo "$created" | jq -r .id)
[[ "$TOKEN" == ebk_* ]] && ok "token: created (${TOKEN:0:10}…)" || bad "token: $created"
echo "更新 $(date)" >> "$W/photos/说明.txt"
# docs/user/API.md 的例子，原样执行
EB=$API PLAN=$PID TOKEN=$TOKEN bash -c "$(sed -n '/^\*\*立即运行一个任务/,/^```$/{/^```bash$/,/^```$/p}' "$W/docs/user/API.md" | sed '1d;$d' | sed '/^PLAN=/d')" > "$W/api-example.out" 2>&1
if jq -se 'length == 1 and .[0].status == "success" and (.[0].snapshotId | length) == 64' "$W/api-example.out" > /dev/null; then
  ok "token: API.md example triggered a backup and got the result: $(jq -c . "$W/api-example.out")"
else
  bad "token: API.md example: $(head -c 400 "$W/api-example.out")"
fi
code=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$API/tokens")
[ "$code" = 403 ] && ok "token: cannot manage tokens (403)" || bad "token: /tokens $code"
used=$(call GET /tokens | jq -r '.[0].lastUsedAt // empty')
[ -n "$used" ] && ok "token: last used recorded" || bad "token: lastUsedAt empty"
call DELETE "/tokens/$TID" > /dev/null
code=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$API/overview")
[ "$code" = 401 ] && ok "token: revoked token rejected (401)" || bad "token: after revoke $code"
spec=$(curl -fs "$API/openapi.yaml")
[[ "$spec" == "openapi: 3.1.0"* ]] && ok "api: openapi.yaml served without login" || bad "api: openapi.yaml"

# ── 3. 安全检查 ───────────────────────────────────────────
hdr=$(curl -sI "http://127.0.0.1:$PORT/")
for want in "Content-Security-Policy: default-src 'self'; script-src 'self'" "X-Frame-Options: DENY" "X-Content-Type-Options: nosniff" "Referrer-Policy: no-referrer"; do
  echo "$hdr" | grep -qiF "$want" && ok "headers: $want" || bad "headers: missing $want"
done
curl -sI -b "$JAR" "$API/overview" | grep -qi '^Cache-Control: no-store' && ok "headers: API no-store" || bad "headers: API cache-control"
code=$(curl -s -o /dev/null -w '%{http_code}' -b "$JAR" -X POST -H 'Content-Type: text/plain' -d '{}' "$API/plans/$PID/run")
[ "$code" = 415 ] && ok "csrf: text/plain POST rejected (415)" || bad "csrf: $code"
for p in "../" "photos/../../etc" "photos/outside-link"; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -b "$JAR" -G --data-urlencode "root=sources" --data-urlencode "path=$p" "$API/fs")
  [ "$code" = 400 ] || [ "$code" = 404 ] && ok "path: /fs path=$p rejected ($code)" || bad "path: /fs $p -> $code"
done
call GET "/fs?root=sources&path=photos" | jq -e '[.entries[].name] | index("outside-link") == null' > /dev/null \
  && ok "path: symlink to outside not listed" || bad "path: symlink listed: $(call GET "/fs?root=sources&path=photos" | jq -c .)"
res=$(call POST /plans "{\"name\":\"x\",\"sources\":[\"photos/outside-link\"],\"targets\":[\"$RID\"]}")
echo "$res" | jq -e '.error.code == "bad_request"' > /dev/null && ok "path: plan source through symlink rejected" || bad "path: plan source: $res"
code=$(curl -s -o /dev/null -w '%{http_code}' -b "$JAR" -X POST -H 'Content-Type: application/json' -d '{"target":"new"}' "$API/repositories/$RID/snapshots/latest/restore")
[ "$code" = 400 ] && ok "path: snapshot id 'latest' rejected" || bad "path: restore latest $code"
# 数据库文件、容器日志里没有明文的密码、密钥和令牌。data 下的文件属主是 root，在容器里搜；
# 先确认搜得到一个肯定在里面的值（实例名），免得搜索本身出错时误报通过
d "logs eb-m6" > "$W/container.log" 2>&1
found() { d "exec eb-m6 grep -raqF -e '$1' /data" || grep -aqF -e "$1" "$W/container.log"; }
found "M6" && ok "secrets: search works (instance name found)" || bad "secrets: search does not work"
for secret in "$PASS" "$RPW" eb-test-secret-123 "$TOKEN"; do
  if found "$secret"; then
    bad "secrets: ${secret:0:6}… found in plain text"
  else
    ok "secrets: ${secret:0:6}… not in the database or the container log"
  fi
done

# ── 4. 灾难恢复演练 ───────────────────────────────────────
SNAPS=$(call GET "/repositories/$RID/snapshots" | jq length)
d "rm -f eb-m6" > /dev/null
d "run --rm -v '$W':/w --entrypoint sh easybackup:local -c 'rm -rf /w/data /w/cache /w/restore'" > /dev/null
[ ! -e "$W/data" ] && [ ! -e "$W/cache" ] && ok "dr: container, /data and /cache deleted" || bad "dr: delete"
# 官方发布页的 restic（不用 EasyBackup 镜像里的），校验 SHA-256
R=$W/dr; mkdir -p "$R"
curl -fsSL --retry 5 --retry-all-errors -o "$R/restic.bz2" https://github.com/restic/restic/releases/download/v0.20.0/restic_0.20.0_linux_amd64.bz2
echo "0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7  $R/restic.bz2" | sha256sum -c - > /dev/null && ok "dr: official restic 0.20.0 verified" || bad "dr: restic checksum"
bunzip2 "$R/restic.bz2" && chmod +x "$R/restic"
# 按恢复凭据里写的命令；S3 端点只在 compose 网络里，地址换成它的 IP
S3IP=$(d "inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' eb-m6-s3")
cmds=$(sed -n "s/^   \(export .*\)/\1/p" "$W/kit.txt" | sed "s#//eb-s3:#//$S3IP:#")
opts=$(sed -n 's/^   restic \(.*\) snapshots$/\1/p' "$W/kit.txt")
env -i PATH=/usr/bin:/bin HOME="$R" sh -c "$cmds
'$R/restic' --no-cache $opts snapshots --json > '$R/snapshots.json' &&
'$R/restic' --no-cache $opts restore latest --target '$R/out' > '$R/restore.log' 2>&1 &&
'$R/restic' --no-cache $opts check > '$R/check.log' 2>&1"
echo "dr exit=$?" >> "$R/restore.log"
n=$(jq length "$R/snapshots.json" 2>/dev/null)
[ "$n" = "$SNAPS" ] && ok "dr: official restic lists $n snapshots with the recovery kit only" || bad "dr: snapshots $n (want $SNAPS) $(tail -3 "$R/restore.log")"
grep -q "no errors were found" "$R/check.log" && ok "dr: restic check passed" || bad "dr: check $(tail -3 "$R/check.log")"
# 快照里的路径是 /sources/photos；符号链接原样恢复（restic 备份的是链接本身）
diffout=$(diff -r --no-dereference "$W/photos" "$R/out/sources/photos" 2>&1)
[ -z "$diffout" ] && ok "dr: restored files identical to the source (diff -r)" || bad "dr: diff: $diffout"

dc "-f docker-compose.yml -f compose.s3.yaml down -v" > /dev/null 2>&1
rm -f "$JAR"
echo "done: $fails failed"
