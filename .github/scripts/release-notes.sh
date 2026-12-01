#!/usr/bin/env bash
# 生成 Release 说明：按 conventional commit 前缀分组
# 用法：release-notes.sh <tag> [上一个tag] [输出文件]
#   tag        必填，如 v1.2.2
#   prev       可选，留空自动取 tag 前一个 v* 标签
#   输出文件   可选，默认 .release-notes.md
# 环境变量：GITHUB_REPOSITORY / GITHUB_SERVER_URL（GitHub Actions 自动注入）
set -euo pipefail

tag="${1:?用法：release-notes.sh <tag> [prev] [out]}"
out="${3:-.release-notes.md}"
# 产物文件名由 build.sh 按 VERSION 文件生成（形如 notify-hub-v1.2.2-linux-amd64.tar.gz），
# 这里以 VERSION 为准，避免 tag 是否带 v 前缀导致下载链接 404。
if [ -f VERSION ]; then
  version="$(tr -d '[:space:]' < VERSION)"
else
  version="$tag"
fi
server="${GITHUB_SERVER_URL:-https://github.com}"
repo="${GITHUB_REPOSITORY:-CJSen/notify-hub}"
base="$server/$repo"

# 终点：本地有该 tag 就用 tag，否则（手动触发、tag 尚未创建）用 HEAD
if git rev-parse -q --verify "refs/tags/$tag" >/dev/null 2>&1; then
  end_ref="$tag"
else
  end_ref="HEAD"
fi

# 起点：显式传入 > 终点前一个 v* 标签
prev="${2:-}"
if [ -z "$prev" ]; then
  if [ "$end_ref" = "HEAD" ]; then
    prev=$(git describe --tags --abbrev=0 --match 'v*' "$end_ref" 2>/dev/null || true)
  else
    prev=$(git describe --tags --abbrev=0 --match 'v*' "$end_ref^" 2>/dev/null || true)
  fi
fi
[ "$prev" = "$tag" ] && prev=""

if [ -n "$prev" ]; then
  range="$prev..$end_ref"
  compare="$prev...$tag"
  scope_note="\`$prev\` → \`$tag\`"
else
  range="$end_ref"
  compare="$tag"
  scope_note="\`$tag\`（首个版本）"
fi

count=$(git rev-list --count "$range" 2>/dev/null || echo 0)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for k in feat fix perf refactor docs build ci test other; do : >"$tmp/$k"; done

while IFS=$'\t' read -r sha subject; do
  [ -n "${sha:-}" ] || continue
  type="other"; text="$subject"; scope=""
  # 正则放变量里：bash 3.2（macOS 自带）直接内联含 ') ?' 的模式会解析失败
  cc_re='^([A-Za-z]+)(\(([^)]*)\))?!?:[[:space:]]*(.+)$'
  if [[ "$subject" =~ $cc_re ]]; then
    type=$(printf '%s' "${BASH_REMATCH[1]}" | tr '[:upper:]' '[:lower:]')
    scope="${BASH_REMATCH[3]}"
    text="${BASH_REMATCH[4]}"
  fi
  case "$type" in
    feat|feature) key=feat ;;
    fix|bugfix|hotfix) key=fix ;;
    perf) key=perf ;;
    refactor) key=refactor ;;
    docs|doc) key=docs ;;
    build) key=build ;;
    ci) key=ci ;;
    test|tests) key=test ;;
    chore|style|revert|release) key=other ;;
    *) key=other ;;
  esac
  prefix=""
  [ -n "$scope" ] && prefix="**${scope}**："
  printf -- '- %s%s（[%s](%s/commit/%s)）\n' "$prefix" "$text" "$sha" "$base" "$sha" >>"$tmp/$key"
done < <(git log --no-merges --reverse --pretty=format:'%h%x09%s' "$range")

section() {
  [ -s "$tmp/$1" ] || return 0
  printf '### %s\n\n' "$2"
  cat "$tmp/$1"
  printf '\n'
}

{
  echo "## 更新内容"
  echo
  echo "对比区间：$scope_note ，共 **$count** 个提交。"
  echo
  section feat "✨ 新功能"
  section fix "🐛 问题修复"
  section perf "⚡ 性能优化"
  section refactor "♻️ 重构"
  section docs "📝 文档"
  section build "📦 构建"
  section ci "🔧 CI"
  section test "✅ 测试"
  section other "🔹 其他"

  echo "## 下载"
  echo
  echo "| 平台 | 架构 | 文件 |"
  echo "| --- | --- | --- |"
  printf '| macOS | Apple Silicon (arm64) | [notify-hub-%s-darwin-arm64.tar.gz](%s/releases/download/%s/notify-hub-%s-darwin-arm64.tar.gz) |\n' "$version" "$base" "$tag" "$version"
  printf '| macOS | Intel (amd64) | [notify-hub-%s-darwin-amd64.tar.gz](%s/releases/download/%s/notify-hub-%s-darwin-amd64.tar.gz) |\n' "$version" "$base" "$tag" "$version"
  printf '| Linux | arm64 | [notify-hub-%s-linux-arm64.tar.gz](%s/releases/download/%s/notify-hub-%s-linux-arm64.tar.gz) |\n' "$version" "$base" "$tag" "$version"
  printf '| Linux | amd64 | [notify-hub-%s-linux-amd64.tar.gz](%s/releases/download/%s/notify-hub-%s-linux-amd64.tar.gz) |\n' "$version" "$base" "$tag" "$version"
  printf '| Windows | arm64 | [notify-hub-%s-windows-arm64.zip](%s/releases/download/%s/notify-hub-%s-windows-arm64.zip) |\n' "$version" "$base" "$tag" "$version"
  printf '| Windows | amd64 | [notify-hub-%s-windows-amd64.zip](%s/releases/download/%s/notify-hub-%s-windows-amd64.zip) |\n' "$version" "$base" "$tag" "$version"
  echo
  echo "校验和见 \`SHA256SUMS\`（全部产物 + 哈希）。"
  echo
  echo "**完整变更**：$base/compare/$compare"
} >"$out"

echo "✓ release 说明已生成：${out}（${count} 个提交）"
