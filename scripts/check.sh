#!/usr/bin/env bash
# 本地运行的全部检查。用法：bash scripts/check.sh [server|web]...
# Windows 上需要 Git Bash。
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
targets=("$@")
[[ ${#targets[@]} -eq 0 ]] && targets=(server web)

# 生成的代码提交在仓库里（docs/02 §7）。重新生成后与已提交的内容比较，不一致说明忘了提交。
# 还没有提交过的文件不比较（刚生成、准备第一次提交时）。
check_generated() {
  if ! git -C "$root" rev-parse --verify -q HEAD >/dev/null; then return; fi
  local changed
  changed="$(git -C "$root" status --porcelain -- "$@")"
  [[ -z "$changed" ]] || { echo "generated code differs from the committed version:"; echo "$changed"; exit 1; }
}

for t in "${targets[@]}"; do
  echo "==> $t"
  case "$t" in
    server)
      cd "$root/server"
      go generate ./...
      check_generated server/internal/httpapi/api.gen.go server/internal/httpapi/openapi.yaml server/internal/db/store
      unformatted="$(gofmt -l .)"
      [[ -z "$unformatted" ]] || { echo "gofmt: $unformatted"; exit 1; }
      go vet ./...
      # -race 需要 cgo，Windows 上通常没有 C 编译器。-short 跳过要等超时的慢测试；
      # 连测试端点的集成测试在端点没起来时自动跳过（bash dev/endpoints.sh start）。-p 1 让各包依次运行：
      # 几个包的集成测试同时打本机的 rclone serve webdav 时偶尔超时
      if [[ "$(go env CGO_ENABLED)" == "1" ]]; then go test -short -race -p 1 ./...; else go test -short -p 1 ./...; fi
      ;;
    web)
      cd "$root/web"
      pnpm install --frozen-lockfile
      pnpm gen:api
      check_generated web/src/api/schema.d.ts
      pnpm lint
      pnpm typecheck
      pnpm test
      pnpm build
      ;;
    *)
      echo "unknown target: $t" >&2
      exit 2
      ;;
  esac
done
echo "all checks passed"
