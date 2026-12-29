#Requires -Version 7.3
# 不依赖 Visual Studio、管理员权限或插件符号链接。仅用于已验证的 x64 工具链。
param(
    [string]$FlutterRoot="$HOME\tools\flutter",
    [string]$LlvmRoot="$HOME\tools\llvm-mingw-20261215-ucrt-x86_64",
    [string]$SevenZip="$env:ProgramFiles\7-Zip\7z.exe",
    [switch]$DartOnly
)
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
$env:FLUTTER_ROOT=$FlutterRoot
$env:Path="$FlutterRoot\bin\cache\dart-sdk\bin;$FlutterRoot\bin;$env:Path"
$dest="$env:LOCALAPPDATA\LitePlay\client"
$cache="$env:LOCALAPPDATA\LitePlay\build"
$engine="$FlutterRoot\bin\cache\artifacts\engine"
$win="$engine\windows-x64-release"
$cpp="$engine\windows-x64\cpp_client_wrapper"
$cc="$LlvmRoot\bin\clang++.exe"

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

$package=$null
Push-Location $PSScriptRoot
try{
    dart pub get --enforce-lockfile
    flutter assemble --output=build '-dTargetPlatform=windows-x64' '-dBuildMode=release' '-dTargetFile=lib/main.dart' release_bundle_windows-x64_assets
    New-Item -ItemType Directory -Force "$dest\data",$cache | Out-Null
    if(!$DartOnly){
        Expand-LitePlayDependency mpv 'https://github.com/media-kit/libmpv-win32-video-build/releases/download/2023-09-24/mpv-dev-x86_64-20230924-git-652a1dd.7z' 'DCE982222D7A23E4A1C6F0FB6CC39F6E899A6714624B95EA49CFF6558EE97572'
        Expand-LitePlayDependency angle 'https://github.com/alexmercerind/flutter-windows-ANGLE-OpenGL-ES/releases/download/v1.0.1/ANGLE.7z' 'CC5911BB15D596FD5A2B362613AD35B7093B427117269A7359054A65746A5F9A'
        $packages=(Get-Content .dart_tool/package_config.json -Raw | ConvertFrom-Json).packages
        $video=Join-Path ([uri]($packages | Where-Object name -eq media_kit_video).rootUri).LocalPath windows
        $libs=Join-Path ([uri]($packages | Where-Object name -eq media_kit_libs_windows_video).rootUri).LocalPath windows
        $runner="$PSScriptRoot\windows\runner"
        $obj="$cache\obj"
        New-Item -ItemType Directory -Force "$obj\flutter" | Out-Null
        Copy-Item tool/register.h "$obj\flutter\generated_plugin_registrant.h" -Force
        # Clang 对字符串常量的检查更严格。仅修改构建目录中的编译副本，保留原始包。
        (Get-Content "$video\video_output.cc" -Raw) -replace '(MPV_RENDER_PARAM_API_TYPE, )(MPV_RENDER_API_TYPE_\w+)','$1const_cast<char*>($2)' -replace 'MPV_RENDER_PARAM_SW_FORMAT, "rgb0"','MPV_RENDER_PARAM_SW_FORMAT, const_cast<char*>("rgb0")' |
            Set-Content "$obj\video_output.cc"
        # MinGW 的旧 d3d.h 和 d3d11.h 会重复定义颜色结构。该插件只使用 D3D11。
        $opts=@('-std=c++17','-DNDEBUG','-DUNICODE','-D_UNICODE','-DNOMINMAX','-DFLUTTER_PLUGIN_IMPL',
            '-D_WIN32_WINNT=0x0A00','-D__WINE_D3D_H','-include','iterator',"-I$cpp\include","-I$win",
            "-I$cache\angle\include","-I$cache\mpv\include\mpv","-I$video\include","-I$video","-I$libs\include","-I$obj")
        $sources=@("$cpp\core_implementations.cc","$cpp\standard_codec.cc","$cpp\plugin_registrar.cc",
            "$cpp\flutter_engine.cc","$cpp\flutter_view_controller.cc","$obj\video_output.cc")
        $sources+=(Get-ChildItem "$video\*.cc","$libs\*.cpp","$runner\*.cpp" | Where-Object Name -ne 'video_output.cc').FullName
        $objects=@()
        foreach($source in $sources){
            $file=Join-Path $obj ((Split-Path $source -Leaf)+'.o')
            & $cc @opts -c $source -o $file
            $objects+=$file
        }
        $manifest=("$runner\runner.exe.manifest").Replace('\','/')
        ('1 24 "'+$manifest+'"') | Set-Content "$obj\manifest.rc" -Encoding ascii
        & "$LlvmRoot\bin\windres.exe" -i "$obj\manifest.rc" -o "$obj\manifest.o"
        & $cc -static -municode -mwindows @objects "$obj\manifest.o" "$win\flutter_windows.dll.lib" "$cache\mpv\libmpv.dll.a" "$cache\angle\lib\libEGL.dll.lib" "$cache\angle\lib\libGLESv2.dll.lib" -ld3d11 -ldxgi -ldwmapi -lole32 -lshell32 -ladvapi32 -luuid -o "$obj\LitePlay.exe"
        Copy-Item "$obj\LitePlay.exe","$win\flutter_windows.dll","$cache\mpv\libmpv-2.dll","$cache\angle\*.dll" -Destination $dest -Force
        Copy-Item "$engine\windows-x64\icudtl.dat" -Destination "$dest\data" -Force
        Copy-Item "$win\license.windows_flutter.md" -Destination $dest -Force
    } elseif(!(Test-Path "$dest\LitePlay.exe")){throw '首次构建请勿使用 -DartOnly'}
    Copy-Item build/flutter_assets -Recurse -Destination "$dest\data" -Force
    Copy-Item build/windows/app.so -Destination "$dest\data" -Force
    # 验收脚本继续使用本机运行目录。发行包只收集已知运行库和本轮资源。
    $package=Join-Path $cache ([guid]::NewGuid().ToString('N'))
    $app="$package\player"
    New-Item -ItemType Directory -Path "$app\data" -Force | Out-Null
    Copy-Item "$dest\LitePlay.exe","$dest\flutter_windows.dll","$dest\libmpv-2.dll","$dest\license.windows_flutter.md" -Destination $app
    foreach ($lib in Get-ChildItem "$cache\angle\*.dll") {
        Copy-Item -LiteralPath (Join-Path $dest $lib.Name) -Destination $app
    }
    Copy-Item "$dest\data\icudtl.dat","build\windows\app.so" -Destination "$app\data"
    Copy-Item build\flutter_assets -Recurse -Destination "$app\data"
    $archive="$package\LitePlay-Player-x64.zip"
    [IO.Compression.ZipFile]::CreateFromDirectory($app,$archive)
    python -B "$PSScriptRoot\..\deploy\publish.py" player $archive
} finally {
    Pop-Location
    if ($package -and (Test-Path -LiteralPath $package)) {
        $path=(Resolve-Path -LiteralPath $package).Path
        if ((Split-Path $path -Parent) -eq $cache -and (Split-Path $path -Leaf) -match '^[0-9a-f]{32}$') {
            Remove-Item -LiteralPath $path -Recurse -Force
        }
    }
}
