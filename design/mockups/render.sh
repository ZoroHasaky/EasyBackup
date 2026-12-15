#!/usr/bin/env bash
# 用无头 Edge 把渲染图导出为 PNG（docs/04 §3.9）。用法：bash render.sh [文件名关键字]
# 每页导出浅色、深色两张：png/<页面>-light.png、png/<页面>-dark.png，桌面 1440×900。
set -euo pipefail
cd "$(dirname "$0")"
EDGE="${EDGE:-/c/Program Files (x86)/Microsoft/Edge/Application/msedge.exe}"
PROFILE="$(mktemp -d)"
trap 'rm -rf "$PROFILE"' EXIT
mkdir -p png
# 图标表从产品的 web/src/icons/material.ts 生成，两边用同一份
node tools/gen-icons.mjs

shot() { # 源文件 宽 高 主题
  local src="$1" w="$2" h="$3" theme="$4"
  local out="png/$(basename "${src%.html}")-$theme.png"
  "$EDGE" --headless=new --disable-gpu --hide-scrollbars --no-first-run \
    --user-data-dir="$(cygpath -w "$PROFILE")" --force-device-scale-factor=2 \
    --window-size="$w,$h" --virtual-time-budget=3000 \
    --screenshot="$(cygpath -w "$PWD/$out")" "file:///$(cygpath -m "$PWD/$src")?theme=$theme" >/dev/null 2>&1
  echo "$out"
}

filter="${1:-}"
for f in pages/*.html; do
  [[ -n "$filter" && "$f" != *"$filter"* ]] && continue
  shot "$f" 1440 900 light
  shot "$f" 1440 900 dark
done
