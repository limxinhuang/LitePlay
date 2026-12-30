#Requires -Version 7.3
# 与播放器使用相同的 Flutter x64 + LLVM-MinGW 工具链。只使用本机已缓存的依赖。
param(
    [string]$Destination,
    [string]$RelayAddressFile,
    [switch]$Split,
    [switch]$DartOnly,
    [string]$SevenZip="$env:ProgramFiles\7-Zip\7z.exe",
    [string]$FlutterRoot="$HOME\tools\flutter",
    [string]$LlvmRoot="$HOME\tools\llvm-mingw-20261215-ucrt-x86_64"
)
if ($Split) {
    & "$PSScriptRoot\build-split.ps1" -Destination $Destination -FlutterRoot $FlutterRoot -LlvmRoot $LlvmRoot
    return
}
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
if ($Destination) {
    $dest=$ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination)
    if (Test-Path -LiteralPath $dest) { throw '自定义输出请指定新的目录。' }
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

$cache="$env:LOCALAPPDATA\LitePlay\build"
$desktop=(Resolve-Path "$PSScriptRoot\..\desktop").Path
$obj=Join-Path $desktop 'build\portable'
$stage=$null
function Expand-LitePlayDependency($name,$url,$sha) {
    $archive="$cache\$name.7z"
    if(!(Test-Path -LiteralPath $archive)){
        curl.exe --retry 2 -fLsS $url -o "$archive.part"
        if((Get-FileHash "$archive.part").Hash -ne $sha){throw "$name 下载校验失败"}
        Move-Item -LiteralPath "$archive.part" -Destination $archive
    }
    if((Get-FileHash $archive).Hash -ne $sha){throw "$name 缓存校验失败"}
    & $SevenZip x $archive "-o$cache\$name" -aoa -bso0
}


Push-Location $desktop
try {
    dart pub get --offline --enforce-lockfile
    New-Item -ItemType Directory -Force "$obj\flutter",$cache | Out-Null
    Copy-Item ..\client\tool\register.h "$obj\flutter\generated_plugin_registrant.h" -Force
    $manifest=("$runner\runner.exe.manifest").Replace('\','/')
    $icon=("$runner\resources\app_icon.ico").Replace('\','/')
    @(('1 24 "'+$manifest+'"'), ('101 ICON "'+$icon+'"')) | Set-Content "$obj\manifest.rc" -Encoding ascii
    Get-Content "$PSScriptRoot/windows/bundle/version.rc" | Add-Content "$obj\manifest.rc" -Encoding ascii
    & "$LlvmRoot\bin\windres.exe" -i "$obj\manifest.rc" -o "$obj\manifest.o"

    if (!$DartOnly -or !(Test-Path "$obj\move_view.dll")) {
        Expand-LitePlayDependency mpv 'https://github.com/media-kit/libmpv-win32-video-build/releases/download/2023-09-24/mpv-dev-x86_64-20230924-git-652a1dd.7z' 'DCE982222D7A23E4A1C6F0FB6CC39F6E899A6714624B95EA49CFF6558EE97572'
        Expand-LitePlayDependency angle 'https://github.com/alexmercerind/flutter-windows-ANGLE-OpenGL-ES/releases/download/v1.0.1/ANGLE.7z' 'CC5911BB15D596FD5A2B362613AD35B7093B427117269A7359054A65746A5F9A'
        $packages=(Get-Content .dart_tool/package_config.json -Raw | ConvertFrom-Json).packages
        $video=Join-Path ([uri]($packages | Where-Object name -eq media_kit_video).rootUri).LocalPath windows
        $libs=Join-Path ([uri]($packages | Where-Object name -eq media_kit_libs_windows_video).rootUri).LocalPath windows
        # Clang 对字符串常量的检查更严格。仅修改构建目录中的编译副本，保留原始包。
        (Get-Content "$video\video_output.cc" -Raw) -replace '(MPV_RENDER_PARAM_API_TYPE, )(MPV_RENDER_API_TYPE_\w+)','$1const_cast<char*>($2)' -replace 'MPV_RENDER_PARAM_SW_FORMAT, "rgb0"','MPV_RENDER_PARAM_SW_FORMAT, const_cast<char*>("rgb0")' |
            Set-Content "$obj\video_output.cc"
        # MinGW 的旧 d3d.h 和 d3d11.h 会重复定义颜色结构。该插件只使用 D3D11。
        $opts=@('-std=c++17','-DLITEPLAY_INTEGRATED','-DNDEBUG','-DUNICODE','-D_UNICODE','-DNOMINMAX','-DFLUTTER_PLUGIN_IMPL',
            '-D_WIN32_WINNT=0x0A00','-D__WINE_D3D_H','-include','iterator',"-I$cpp\include","-I$win",
            "-I$cache\angle\include","-I$cache\mpv\include\mpv","-I$video\include","-I$video","-I$libs\include","-I$obj")
        $sources=@("$cpp\core_implementations.cc","$cpp\standard_codec.cc","$cpp\plugin_registrar.cc",
            "$cpp\flutter_engine.cc","$cpp\flutter_view_controller.cc","$obj\video_output.cc")
        $sources+=(Get-ChildItem "$video\*.cc","$libs\*.cpp","$runner\*.cpp" | Where-Object { $_.Name -notin 'video_output.cc','main.cpp','utils.cpp' }).FullName
        $objects=@()
        foreach($source in $sources){
            $file=Join-Path $obj ((Split-Path $source -Leaf)+'.o')
            & $cc @opts -c $source -o $file
            $objects+=$file
        }

        & $cc -static -shared @objects "$win\flutter_windows.dll.lib" "$cache\mpv\libmpv.dll.a" "$cache\angle\lib\libEGL.dll.lib" "$cache\angle\lib\libGLESv2.dll.lib" -ld3d11 -ldxgi -ldwmapi -lole32 -lshell32 -ladvapi32 -luuid -o "$obj\move_view.dll"
    }
    flutter assemble --output=build '-dTargetPlatform=windows-x64' '-dBuildMode=release' '-dTargetFile=lib/main.dart' release_bundle_windows-x64_assets
    $stage=Join-Path $obj ([guid]::NewGuid().ToString('N'))
    $payload="$stage\runtime"
    New-Item -ItemType Directory -Path "$payload\data" -Force | Out-Null
    Copy-Item "$obj\move_view.dll","$cache\mpv\libmpv-2.dll","$cache\angle\*.dll" -Destination $payload
    Copy-Item "$win\flutter_windows.dll","$win\license.windows_flutter.md" -Destination $payload
    Copy-Item "$engine\windows-x64\icudtl.dat","build\windows\app.so" -Destination "$payload\data"
    Copy-Item build\flutter_assets -Recurse -Destination "$payload\data"
    [IO.Compression.ZipFile]::CreateFromDirectory($payload,"$stage\runtime.zip")
    $server=(Resolve-Path ../server).Path
    Copy-Item "$server\cmd\liteplay-move\main.go","$server\go.sum","$PSScriptRoot\windows\bundle\*.go" -Destination $stage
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
    go -C $stage build -mod=mod -trimpath "-ldflags=$flags" -o "$dest\LitePlay.exe" .
    if (!$Destination) {
        python -B "$PSScriptRoot\..\deploy\publish.py" windows "$dest\LitePlay.exe"
    }
} finally {
    Pop-Location
    if ($stage -and (Test-Path -LiteralPath $stage)) {
        $path=(Resolve-Path -LiteralPath $stage).Path
        if ((Split-Path $path -Parent) -eq $obj -and (Split-Path $path -Leaf) -match '^[0-9a-f]{32}$') {
            Remove-Item -LiteralPath $path -Recurse -Force
        }
    }
}
