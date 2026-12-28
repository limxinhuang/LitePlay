#!/bin/bash
# 在 Mac 构建机上，以单独的 Profile 入口驱动真实播放页，不改 Release 包。
set -euo pipefail
if [[ "$(uname -s)" != Darwin || $# -ne 1 || ! -x "$1" ]]; then
  echo '用法：在 Mac 上运行 bash client/verify-macos.sh /绝对路径/liteplay-darwin-amd64' >&2
  exit 2
fi
server="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
cd "$(dirname "$0")"
command -v ffmpeg >/dev/null || { echo '缺少 FFmpeg' >&2; exit 2; }
flutter pub get --enforce-lockfile
flutter build macos --profile --no-pub --target=tool/playback_check.dart
app=build/macos/Build/Products/Profile/LitePlay.app/Contents/MacOS/LitePlay
test -x "$app"
if /usr/sbin/lsof -nP -iTCP:8080 -sTCP:LISTEN >/dev/null; then
  echo '请先停止现有 8080 服务' >&2
  exit 2
fi
work="$(mktemp -d "${TMPDIR:-/tmp}/liteplay-check.XXXXXXXX")"
pid=
player=
cleanup() {
  if [[ -n "$player" ]]; then kill "$player" 2>/dev/null || true; wait "$player" 2>/dev/null || true; fi
  if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  if [[ -d "$work" && ! -L "$work" && "$(basename "$work")" == liteplay-check.???????? ]]; then
    rm -rf -- "$work"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM
mkdir "$work/media"
marker="$(uuidgen | tr -d '-' | tr 'A-F' 'a-f')"
sample="$work/media/$marker.mkv"
ffmpeg -nostdin -v error -f lavfi -i testsrc2=size=640x360:rate=24 -t 30 -an -c:v libx264 -threads 2 -preset ultrafast -g 24 -pix_fmt yuv420p "$sample"
before="$(shasum -a 256 < "$sample")"
"$server" -media "$work/media" -data "$work/data" &
pid=$!
ready=0
for ((i=0; i<50; i++)); do
  kill -0 "$pid"
  if curl --noproxy '*' -fs --max-time 1 http://127.0.0.1:8080/folders | grep -q "$marker"; then ready=1; break; fi
  sleep 0.2
done
[[ "$ready" == 1 ]] || { echo '临时服务未就绪' >&2; exit 1; }
LITEPLAY_TEST_MARKER="$marker" "$app" > "$work/result" 2>/dev/null &
player=$!
for ((i=0; i<90; i++)); do
  if ! kill -0 "$player" 2>/dev/null; then break; fi
  sleep 1
done
if kill -0 "$player" 2>/dev/null; then echo '播放验收超时' >&2; exit 1; fi
code=0
wait "$player" || code=$?
player=
grep '^LitePlayCheck ' "$work/result" || true
[[ "$code" == 0 && "$before" == "$(shasum -a 256 < "$sample")" ]]
grep -q '^LitePlayCheck decoded 640x360' "$work/result"
grep -q '^LitePlayCheck pass' "$work/result"
