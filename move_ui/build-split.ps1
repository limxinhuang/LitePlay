#Requires -Version 7.3
# 与播放器使用相同的 Flutter x64 + LLVM-MinGW 工具链。只使用本机已缓存的依赖。
param(
    [string]$Destination,
    [string]$FlutterRoot="$HOME\tools\flutter",
    [string]$LlvmRoot="$HOME\tools\llvm-mingw-20261215-ucrt-x86_64"
)
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
if ($Destination) {
    $dest=$ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination)
    if (Test-Path -LiteralPath $dest) { throw '自定义输出请指定新的目录。' }
} else { throw '请指定独立的分体调试目录。' }
if (!(Get-Command go -ErrorAction SilentlyContinue)) {
    $env:Path="$HOME\tools\go1.26.12\go\bin;$env:Path"
}
$env:FLUTTER_ROOT=$FlutterRoot
$env:Path="$FlutterRoot\bin\cache\dart-sdk\bin;$FlutterRoot\bin;$env:Path"
$engine="$FlutterRoot\bin\cache\artifacts\engine"
$win="$engine\windows-x64-release"
$cpp="$engine\windows-x64\cpp_client_wrapper"
$cc="$LlvmRoot\bin\clang++.exe"
$runner="$PSScriptRoot\windows\runner"
Push-Location $PSScriptRoot
try {
    flutter pub get --offline --enforce-lockfile
    flutter assemble --output=build '-dTargetPlatform=windows-x64' '-dBuildMode=release' '-dTargetFile=lib/main.dart' release_bundle_windows-x64_assets
    $obj=Join-Path $PSScriptRoot 'build\portable'
    New-Item -ItemType Directory -Force $obj | Out-Null
    $sources=@("$cpp\core_implementations.cc","$cpp\standard_codec.cc","$cpp\plugin_registrar.cc",
        "$cpp\flutter_engine.cc","$cpp\flutter_view_controller.cc","$PSScriptRoot\windows\flutter\generated_plugin_registrant.cc",
        "$runner\main.cpp","$runner\win32_window.cpp","$runner\utils.cpp","$runner\flutter_window.cpp")
    $manifest=("$runner\runner.exe.manifest").Replace('\','/')
    $icon=("$runner\resources\app_icon.ico").Replace('\','/')
    @(('1 24 "'+$manifest+'"'), ('101 ICON "'+$icon+'"')) | Set-Content "$obj\manifest.rc" -Encoding ascii
    Get-Content windows/bundle/version.rc | Add-Content "$obj\manifest.rc" -Encoding ascii
    & "$LlvmRoot\bin\windres.exe" -i "$obj\manifest.rc" -o "$obj\manifest.o"
    & $cc -std=c++17 -O2 -static -municode -mwindows -DNDEBUG -DUNICODE -D_UNICODE -DNOMINMAX -D_WIN32_WINNT=0x0A00 -include iterator "-I$cpp\include" "-I$win" "-I$PSScriptRoot\windows" @sources "$obj\manifest.o" "$win\flutter_windows.dll.lib" -ldwmapi -lole32 -lshell32 -ladvapi32 -luuid -o "$obj\LitePlayMove.exe"
    New-Item -ItemType Directory "$dest\data" | Out-Null
    Copy-Item "$obj\LitePlayMove.exe","$win\flutter_windows.dll","$win\license.windows_flutter.md" -Destination $dest
    Copy-Item "$engine\windows-x64\icudtl.dat","build\windows\app.so" -Destination "$dest\data"
    Copy-Item build\flutter_assets -Recurse -Destination "$dest\data"
    go -C ../server build -trimpath -ldflags="-s -w" -o "$dest\liteplay-move.exe" ./cmd/liteplay-move
    Copy-Item Start-Move.cmd -Destination $dest
} finally {
    Pop-Location
}
