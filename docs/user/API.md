# API

EasyBackup 的所有功能都有 REST 接口，Web 界面用的也是它们。接口定义是 OpenAPI 3.1 格式，随程序提供，不需要登录就能取到：

```
http://<NAS 的地址>:8810/api/v1/openapi.yaml
```

可以把它导入 Postman、Insomnia，或者用 openapi-generator 等工具生成客户端。

## API 令牌

脚本不用登录，带一个 API 令牌调用接口：

1. 在“管理 · 系统”的“API 令牌”里点“生成令牌”，填一个名称（例如“每晚的同步脚本”）。
2. 令牌形如 `ebk_` 加 43 个字符，**只显示这一次**，马上复制保存。丢了就吊销后重新生成。
3. 请求时带上请求头 `Authorization: Bearer <令牌>`。

令牌的权限与管理员相同，能做界面上能做的所有事，只有三件事不行：管理令牌、修改密码、注销（返回 403）。令牌长期有效，不用了在系统页吊销，吊销立即生效。列表里有每个令牌的最后使用时间，可以看出哪些还在用。

注意：

- 令牌等于管理员的权限，不要写进别人能看到的地方。脚本里从环境变量或文件读取。
- 经互联网访问时一定要用 HTTPS（放在反向代理后面），否则令牌会以明文传输。
- 修改类的请求（POST、PUT、DELETE）要带 `Content-Type: application/json`，没有请求体时发 `{}`。

## 例子

下面的例子用 `curl` 和 `jq`，先设置两个变量：

```bash
EB=http://192.168.1.10:8810/api/v1
TOKEN=ebk_...
```

**查看概览**

```bash
curl -s -H "Authorization: Bearer $TOKEN" $EB/overview | jq
```

**列出备份任务，找到任务 ID**

```bash
curl -s -H "Authorization: Bearer $TOKEN" $EB/plans | jq '.[] | {id, name}'
```

**立即运行一个任务，等它结束，查看结果**

```bash
PLAN=<任务 ID>
group=$(curl -s -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{}' \
  $EB/plans/$PLAN/run | jq -r .groupId)

# 一个任务有几个目标就有几条运行记录，都带同一个 groupId。全部结束后才算完成
while :; do
  runs=$(curl -s -H "Authorization: Bearer $TOKEN" "$EB/runs?planId=$PLAN&limit=20" \
    | jq --arg g "$group" '[.[] | select(.groupId == $g)]')
  if echo "$runs" | jq -e 'all(.status != "queued" and .status != "running")' >/dev/null; then break; fi
  sleep 10
done
echo "$runs" | jq '.[] | {repositoryId, status, snapshotId, error}'
```

运行记录的状态：`queued` 排队中、`running` 运行中、`success` 成功、`warning` 有警告（个别文件没读到）、`failed` 失败、`cancelled` 已取消、`interrupted` 已中断。

这个任务已经在排队或运行时，`/run` 返回 409，错误码 `plan_running`。

**查看一次运行的日志**

```bash
curl -s -H "Authorization: Bearer $TOKEN" $EB/runs/<运行 ID>/log
```

**把一个快照下载成压缩包**

快照 ID 是完整的 64 位，从 `GET /repositories/{id}/snapshots` 或 `GET /plans/{id}/snapshots` 里取。`format` 是 `zip`（默认）或 `tar`，`-OJ` 用服务端给的文件名保存：

```bash
curl -fOJ -H "Authorization: Bearer $TOKEN" "$EB/repositories/<仓库 ID>/snapshots/<快照 ID>/download?format=tar"
```

仓库正在运行别的操作时返回 409 `repository_busy`。开始传输后出错只能断开连接，curl 报错退出，得到的文件不完整。

## 错误

出错时返回统一的 JSON：

```json
{ "error": { "code": "plan_running", "message": "this plan is already queued or running" } }
```

`code` 是机器可读的错误码，脚本按它判断；`message` 是英文的说明。常见的：

| HTTP | code | 意思 |
|---|---|---|
| 401 | `unauthorized` | 没有带令牌，或令牌不对、已吊销 |
| 403 | `forbidden` | 令牌不能调用这个接口（管理令牌、修改密码、注销） |
| 404 | `not_found` | ID 不存在 |
| 409 | `plan_running`、`repository_busy` 等 | 状态冲突，稍后再试 |
| 415 | `unsupported_media_type` | 修改类请求没有带 `Content-Type: application/json` |
| 503 | `setup_required` | 还没有完成初始化 |

## 实时推送

`GET /api/v1/events` 是 SSE 流，事件有 `run.updated`（运行记录状态变化）、`run.progress`（进度，每秒最多一次）、`repository.updated`、`alert.updated`。也可以带令牌订阅：

```bash
curl -N -H "Authorization: Bearer $TOKEN" $EB/events
```

## 版本

路径里的 `v1` 是接口的大版本。同一个大版本内只增加接口和字段，不删除、不改变含义，脚本应忽略不认识的字段。
