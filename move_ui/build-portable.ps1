#Requires -Version 7.3
# 与播放器使用相同的 Flutter x64 + LLVM-MinGW 工具链。只使用本机已缓存的依赖。
param(
    [string]$Destination,
    [string]$RelayAddressFile,
    [switch]$Split,
    [string]$FlutterRoot="$HOME\tools\flutter",
    [string]$LlvmRoot="$HOME\tools\llvm-mingw-20261215-ucrt-x86_64"
)
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
if ($Destination) {
    $dest=$ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination)
    if (Test-Path -LiteralPath $dest) { throw '自定义输出请指定新的目录。' }
} elseif ($Split) {
    throw '分体调试版请用 -Destination 指定独立的新目录。'
} elseif (!$RelayAddressFile) {
    $RelayAddressFile="$env:LOCALAPPDATA\LitePlay\relay-address.txt"
    if (!(Test-Path -LiteralPath $RelayAddressFile)) { throw '请先用 -RelayAddressFile 指定公网中转地址文件。' }
}
if (!(Get-Command go -ErrorAction SilentlyContinue)) {
    $env:Path="$HOME\tools\go1.26.12\go\bin;$env:Path"
}
$address=''
if($RelayAddressFile){
    $address=(Get-Content -Raw -LiteralPath $RelayAddressFile).Trim()
    if ($address -notmatch '^([0-9]{1,3}\.){3}[0-9]{1,3}:(7099|18083|18093)$' -or ![ipaddress]::TryParse($address.Split(':')[0],[ref]$null)) { throw '中转地址格式无效' }
}
$env:FLUTTER_ROOT=$FlutterRoot
$env:Path="$FlutterRoot\bin\cache\dart-sdk\bin;$FlutterRoot\bin;$env:Path"
$engine="$FlutterRoot\bin\cache\artifacts\engine"
$win="$engine\windows-x64-release"
$cpp="$engine\windows-x64\cpp_client_wrapper"
$cc="$LlvmRoot\bin\clang++.exe"
$runner="$PSScriptRoot\windows\runner"
$stage=$null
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
    if (!$Split) {
        $stage=Join-Path $obj ([guid]::NewGuid().ToString('N'))
        $payload="$stage\runtime"
        New-Item -ItemType Directory -Path "$payload\data" -Force | Out-Null
        $sources=$sources.Where({$_ -ne "$runner\main.cpp" -and $_ -ne "$runner\utils.cpp"})
        $sources+="$runner\desktop.cpp"
        & $cc -std=c++17 -O2 -static -shared -DLITEPLAY_INTEGRATED -DNDEBUG -DUNICODE -D_UNICODE -DNOMINMAX -D_WIN32_WINNT=0x0A00 -include iterator "-I$cpp\include" "-I$win" "-I$PSScriptRoot\windows" @sources "$win\flutter_windows.dll.lib" -ldwmapi -lole32 -lshell32 -ladvapi32 -luuid -o "$payload\move_view.dll"
        Copy-Item "$win\flutter_windows.dll","$win\license.windows_flutter.md" -Destination $payload
        Copy-Item "$engine\windows-x64\icudtl.dat","build\windows\app.so" -Destination "$payload\data"
        Copy-Item build\flutter_assets -Recurse -Destination "$payload\data"
        [IO.Compression.ZipFile]::CreateFromDirectory($payload,"$stage\runtime.zip")
        $server=(Resolve-Path ../server).Path
        Copy-Item "$server\cmd\liteplay-move\main.go","$server\go.sum","$PSScriptRoot\windows\bundle\desktop_windows.go" -Destination $stage
        Copy-Item "$obj\manifest.o" "$stage\desktop_windows_amd64.syso"
        go -C $stage mod init liteplay/server/moveapp
        go -C $stage mod edit '-require=liteplay/server@v0.0.0' "-replace=liteplay/server=$server"
        $flags='-s -w -H=windowsgui'
        if ($address) { $flags+=" -X main.bundledAddress=$address" }
        if ($Destination) {
            New-Item -ItemType Directory -Path $dest | Out-Null
        } else {
            $dest=$stage
        }
        go -C $stage build -mod=mod -trimpath "-ldflags=$flags" -o "$dest\LitePlayMove.exe" .
        if (!$Destination) {
            python -B "$PSScriptRoot\..\deploy\publish.py" windows "$dest\LitePlayMove.exe"
        }
        return
    }
    & $cc -std=c++17 -O2 -static -municode -mwindows -DNDEBUG -DUNICODE -D_UNICODE -DNOMINMAX -D_WIN32_WINNT=0x0A00 -include iterator "-I$cpp\include" "-I$win" "-I$PSScriptRoot\windows" @sources "$obj\manifest.o" "$win\flutter_windows.dll.lib" -ldwmapi -lole32 -lshell32 -ladvapi32 -luuid -o "$obj\LitePlayMove.exe"
    New-Item -ItemType Directory "$dest\data" | Out-Null
    Copy-Item "$obj\LitePlayMove.exe","$win\flutter_windows.dll","$win\license.windows_flutter.md" -Destination $dest
    Copy-Item "$engine\windows-x64\icudtl.dat","build\windows\app.so" -Destination "$dest\data"
    Copy-Item build\flutter_assets -Recurse -Destination "$dest\data"
    go -C ../server build -trimpath -ldflags="-s -w" -o "$dest\liteplay-move.exe" ./cmd/liteplay-move
    Copy-Item Start-Move.cmd -Destination $dest
} finally {
    Pop-Location
    if ($stage -and (Test-Path -LiteralPath $stage)) {
        $path=(Resolve-Path -LiteralPath $stage).Path
        if ((Split-Path $path -Parent) -eq $obj -and (Split-Path $path -Leaf) -match '^[0-9a-f]{32}$') {
            Remove-Item -LiteralPath $path -Recurse -Force
        }
    }
}
