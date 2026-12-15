#!/usr/bin/env bash
# 下载开发机用的 restic、rclone 到 dev/bin（不提交到仓库，docs/05 §2.3）。版本与 deploy/Dockerfile 相同，
# 校验值取自官方发布页的 SHA256SUMS。用法：bash dev/get-engines.sh
# Windows 上下载 windows-amd64 版，其他系统按 uname 选 linux / darwin。
# 开发机连 GitHub 很慢时，可以在别处下载好官方的压缩包，放进一个目录，用 ENGINES_DIR=<目录> 指过来，
# 文件名保持官方的原名。同样会校验 SHA-256。
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
RESTIC_VERSION=0.20.0
RCLONE_VERSION=1.76.1
bin="$root/dev/bin"
mkdir -p "$bin"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

case "$(uname -s)" in
  MINGW* | MSYS* | CYGWIN*) os=windows ext=.exe ;;
  Linux) os=linux ext= ;;
  Darwin) os=darwin ext= ;;
  *) echo "unsupported OS $(uname -s)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "unsupported arch $(uname -m)" >&2; exit 1 ;;
esac

declare -A SHA=(
  [restic-windows-amd64]=bba9061c3dce081701ab353ec8cb73a78be73b71a538aad560f2d1067602b7fe
  [restic-linux-amd64]=0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7
  [restic-linux-arm64]=1188daded239bccb5952a01d2ad33e77a0d3dc34f9d9fc1e7fdda618d44938ef
  [rclone-windows-amd64]=dd427474e0cdb8bf1461c742340c893f153ec7bede92e5c1c80659248ec1dfa8
  [rclone-linux-amd64]=76e009a1d5d9325eeec3f9e0f6140c48f7b06a8cc66cec4d8ce8f1024ffa6c31
  [rclone-linux-arm64]=3eef4b7ed3f71f9d8c37ab63939caafb35f61441819bb91c53b4ce5c1181c698
)
get() { # 保存为 输出文件 地址
  local local_copy="${ENGINES_DIR:-}/${2##*/}"
  if [[ -n "${ENGINES_DIR:-}" && -f "$local_copy" ]]; then cp "$local_copy" "$1"; return; fi
  curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -o "$1" "$2"
}
verify() { # 文件 键
  local want="${SHA[$2]:-}"
  [[ -n "$want" ]] || { echo "no checksum for $2" >&2; exit 1; }
  echo "$want  $1" | sha256sum -c - >/dev/null || { echo "checksum mismatch for $2" >&2; exit 1; }
}

if [[ "$os" == windows ]]; then
  get "$tmp/restic.zip" "https://github.com/restic/restic/releases/download/v$RESTIC_VERSION/restic_${RESTIC_VERSION}_windows_$arch.zip"
  verify "$tmp/restic.zip" "restic-$os-$arch"
  unzip -q -o "$tmp/restic.zip" -d "$tmp/restic"
  mv "$tmp/restic/restic_${RESTIC_VERSION}_windows_$arch.exe" "$bin/restic.exe"
else
  get "$tmp/restic.bz2" "https://github.com/restic/restic/releases/download/v$RESTIC_VERSION/restic_${RESTIC_VERSION}_${os}_$arch.bz2"
  verify "$tmp/restic.bz2" "restic-$os-$arch"
  bunzip2 -c "$tmp/restic.bz2" > "$bin/restic" && chmod +x "$bin/restic"
fi
# 与 Dockerfile 一样从 GitHub 发布页下载
get "$tmp/rclone.zip" "https://github.com/rclone/rclone/releases/download/v$RCLONE_VERSION/rclone-v$RCLONE_VERSION-$os-$arch.zip"
verify "$tmp/rclone.zip" "rclone-$os-$arch"
unzip -q -o "$tmp/rclone.zip" -d "$tmp/rclone"
mv "$tmp/rclone/rclone-v$RCLONE_VERSION-$os-$arch/rclone$ext" "$bin/rclone$ext"
chmod +x "$bin/rclone$ext"

"$bin/restic$ext" version
"$bin/rclone$ext" version | head -1
