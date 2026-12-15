#!/usr/bin/env bash
# 在开发机上把要部署的代码打成 dev/data/easybackup-src.tar.gz，供上传到 fn（docs/05 §2.4）。
# 打包的是 git 索引里的文件（已提交或已暂存的），没有提交过也能用；未暂存的改动和 .gitignore 里的文件不进包。
# 上传和在 fn 上执行 deploy.sh 通过 MyTerminal 里保存的 SSH 连接“fn”完成。
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/dev/data/easybackup-src.tar.gz"
mkdir -p "$root/dev/data"
cd "$root"
git ls-files -z | tar --null -T - -czf "$out"
echo "$out ($(du -h "$out" | cut -f1))"
