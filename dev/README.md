# 开发环境

## 准备

| 工具 | 说明 |
|---|---|
| Go 1.27 | 服务端；`oapi-codegen`、`sqlc` 作为 go tool 记在 `server/go.mod` 里，不用单独安装 |
| Node.js 24 + pnpm 10 | Web |
| restic、rclone | 放在 `dev/bin/`（不提交到仓库），M1-8 补上下载脚本 |

在 Git Bash 中，以 `/` 开头的参数和环境变量值会被改写成 Windows 路径，需要时先设置 `MSYS_NO_PATHCONV=1`。

## 检查

```bash
bash scripts/check.sh            # 服务端、Web 全部检查
bash scripts/check.sh server     # 只检查服务端
```

## 代码生成

| 来源 | 生成 | 命令 |
|---|---|---|
| `api/openapi.yaml` | `server/internal/httpapi/api.gen.go` | `cd server && go generate ./...` |
| `server/internal/db/queries/*.sql` | `server/internal/db/store/` | 同上 |
| `api/openapi.yaml` | `web/src/api/schema.d.ts` | `cd web && pnpm gen:api` |

生成的代码提交到仓库。`scripts/check.sh` 会重新生成一遍，与已提交的内容不一致时报错。
