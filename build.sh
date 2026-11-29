#!/usr/bin/env bash
# notify-hub 交叉编译脚本
#   平台：windows / linux / darwin  ×  amd64 / arm64（共 6 个目标）
#   产物：dist/notify-hub-<version>-<os>-<arch>[.exe]
#         dist/notify-hub-<version>-<os>-<arch>.tar.gz|.zip
#         dist/SHA256SUMS
#
# 依赖：go 1.21+（SQLite 使用纯 Go 驱动 modernc.org/sqlite，因此 CGO_ENABLED=0 可交叉编译）
#
# 用法：
#   ./build.sh                          # 编译全部 6 个平台 + 压缩包 + 校验和
#   ./build.sh --no-archive             # 只出裸二进制
#   ./build.sh -p linux/arm64 -p darwin/amd64   # 指定平台，可多次或逗号分隔
#   ./build.sh -p windows/amd64 --no-archive -o /tmp/out -j 2
set -euo pipefail

APP="notify-hub"
MAIN="./cmd/notify-hub"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

ALL_TARGETS=(
  windows/amd64
  windows/arm64
  linux/amd64
  linux/arm64
  darwin/amd64
  darwin/arm64
)

OUT="${OUT:-$ROOT/dist}"
ARCHIVE="${ARCHIVE:-1}"
J="${JOBS:-4}"
TARGETS=()
LD_FLAGS="${LD_FLAGS:--s -w}"

usage() { sed -n '2,17p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

# ---------- 单目标编译（由 xargs 并行调用） ----------
build_one() {
  local pair="$1" goos goarch ext bin archive start end
  goos="${pair%%/*}"
  goarch="${pair##*/}"
  ext=""
  if [ "$goos" = "windows" ]; then ext=".exe"; fi

  bin="$OUT/${APP}-${VERSION}-${goos}-${goarch}${ext}"
  start=$(date +%s)

  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "$LD_FLAGS" -o "$bin" "$MAIN" 2>"$OUT/.${goos}-${goarch}.log" || {
      echo "✗ ${goos}/${goarch} 编译失败"
      sed 's/^/    /' "$OUT/.${goos}-${goarch}.log"
      return 1
    }
  rm -f "$OUT/.${goos}-${goarch}.log"

  if [ "$ARCHIVE" = "1" ]; then
    if [ "$goos" = "windows" ]; then
      archive="$OUT/${APP}-${VERSION}-${goos}-${goarch}.zip"
      rm -f "$archive"
      ( cd "$OUT" && zip -q -j "$archive" "$(basename "$bin")" )
    else
      archive="$OUT/${APP}-${VERSION}-${goos}-${goarch}.tar.gz"
      tar -czf "$archive" -C "$OUT" "$(basename "$bin")"
    fi
  fi

  end=$(date +%s)
  printf "✓ %-14s %8s  %ss\n" "${goos}/${goarch}" "$(du -h "$bin" | cut -f1 | tr -d ' ')" "$((end - start))"
}

# ---------- 并发执行（兼容 macOS 自带 bash 3.2，不依赖 wait -n） ----------
run_all() {
  export OUT VERSION ARCHIVE LD_FLAGS ROOT APP MAIN
  local list
  list=$(printf '%s\n' "$@")
  # 子进程通过 --build-one 回到同一脚本，xargs 负责并发上限
  printf '%s\n' "$list" | xargs -P "$J" -I{} bash "$ROOT/$(basename "${BASH_SOURCE[0]}")" --build-one {} \
    2>&1 | sed 's/^/  /'
}

checksums() {
  local shasum_cmd
  if command -v sha256sum >/dev/null 2>&1; then shasum_cmd=(sha256sum); else shasum_cmd=(shasum -a 256); fi
  ( cd "$OUT" && "${shasum_cmd[@]}" "${APP}-${VERSION}"-* >SHA256SUMS )
  echo "  校验和 → $OUT/SHA256SUMS"
}

main() {
  local v
  while [ $# -gt 0 ]; do
    case "$1" in
      --build-one) build_one "$2"; exit $? ;;
      -p|--platform|--platforms)
        v="${2//,/ }"
        for v in $v; do TARGETS+=("$v"); done
        shift 2 ;;
      -o|--out) OUT="$2"; shift 2 ;;
      -j|--jobs) J="$2"; shift 2 ;;
      --no-archive) ARCHIVE=0; shift ;;
      --archive) ARCHIVE=1; shift ;;
      --ldflags) LD_FLAGS="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) echo "未知参数：$1" >&2; usage >&2; exit 2 ;;
    esac
  done

  cd "$ROOT"
  if [ ${#TARGETS[@]} -eq 0 ]; then TARGETS=("${ALL_TARGETS[@]}"); fi

  # 版本号唯一真源：仓库根目录 VERSION 文件。
  # 先按该文件同步 internal/api/version_gen.go，保证二进制内嵌版本与产物名一致。
  go generate ./internal/api/...

  file_version="$(tr -d '[:space:]' < VERSION)"
  if [ -z "$file_version" ]; then
    echo "✗ VERSION 文件为空，无法确定版本号" >&2; exit 1
  fi
  if [ -n "${VERSION:-}" ] && [ "$VERSION" != "$file_version" ]; then
    echo "✗ VERSION=$VERSION 与 VERSION 文件（$file_version）不一致" >&2
    echo "  版本号只认 VERSION 文件，请直接修改该文件" >&2
    exit 1
  fi
  VERSION="$file_version"

  mkdir -p "$OUT"
  echo "notify-hub ${VERSION}  →  ${OUT}"
  echo "目标：${TARGETS[*]}  并发：${J}  压缩包：$([ "$ARCHIVE" = 1 ] && echo 是 || echo 否)"
  echo

  local t
  for t in "${TARGETS[@]}"; do
    case "$t" in
      windows/amd64|windows/arm64|linux/amd64|linux/arm64|darwin/amd64|darwin/arm64) ;;
      *) echo "不支持的目标：$t（可选：${ALL_TARGETS[*]}）" >&2; exit 2 ;;
    esac
  done

  run_all "${TARGETS[@]}"

  local missing=0
  for t in "${TARGETS[@]}"; do
    local bin="${APP}-${VERSION}-${t%%/*}-${t##*/}"
    if [ "${t%%/*}" = "windows" ]; then bin="${bin}.exe"; fi
    if [ ! -f "$OUT/$bin" ]; then missing=$((missing + 1)); fi
  done
  if [ "$missing" -ne 0 ]; then echo "✗ 有 ${missing} 个目标未产出产物" >&2; exit 1; fi

  checksums
  echo "✅ 全部完成"
}

main "$@"
