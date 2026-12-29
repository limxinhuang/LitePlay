#!/bin/bash
# 在已配置 Xcode 的 Mac 构建，不修改全局 Flutter 设置或签名选项。
set -euo pipefail
cd "$(dirname "$0")"
if [[ "$(uname -s)" != Darwin ]]; then
  echo "需要 macOS 构建机和 Xcode。" >&2
  exit 2
fi
for tool in flutter xcodebuild xcrun pod python3; do
  command -v "$tool" >/dev/null || { echo "缺少 $tool" >&2; exit 2; }
done
xcodebuild -version
flutter --version
pod --version
export FLUTTER_MACOS_ARM64_ONLY=false
flutter pub get --enforce-lockfile
flutter build macos --release --no-pub
app=build/macos/Build/Products/Release/LitePlay.app
test -d "$app/Contents/Frameworks"
test -x "$app/Contents/MacOS/LitePlay"
test -d "$app/Contents/Frameworks/Mpv.framework"
# 构建机可以是 Apple Silicon，交付物必须实际包含 Intel 切片。
check_binary() {
  local binary="$1"
  xcrun lipo -verify_arch x86_64 "$binary" || { echo "缺少 Intel 架构 $(basename "$binary")" >&2; return 1; }
  xcrun otool -arch x86_64 -l "$binary" | awk '
    $1 == "cmd" { legacy = ($2 == "LC_VERSION_MIN_MACOSX") }
    $1 == "minos" || (legacy && $1 == "version") {
      found=1; split($2, v, /[.]/)
      if (v[1]+0 > 12 || (v[1]+0 == 12 && v[2]+0 > 0)) bad=1
    }
    END { if (!found || bad) exit 1 }' || {
      echo "无法确认兼容 macOS 12.0 的最低版本 $(basename "$binary")" >&2
      return 1
    }
}
check_binary "$app/Contents/MacOS/LitePlay"
for framework in "$app"/Contents/Frameworks/*.framework; do
  name="$(basename "$framework" .framework)"
  check_binary "$framework/$name"
done
echo "已完成构建及 Intel 切片检查。仍需在目标 Mac 验证播放。"
archive=build/macos/LitePlay-macOS.zip
ditto -c -k --sequesterRsrc --keepParent "$app" "$archive"
python3 -B ../deploy/publish.py macos "$archive"
