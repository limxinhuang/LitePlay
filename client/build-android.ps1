#Requires -Version 7.3
param([string]$FlutterRoot="$HOME\tools\flutter",[string]$AndroidSdk="$HOME\tools\android-sdk")
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
$env:FLUTTER_ROOT=$FlutterRoot
$env:ANDROID_HOME=$AndroidSdk
$env:ANDROID_SDK_ROOT=$AndroidSdk
$env:Path="$FlutterRoot\bin;$AndroidSdk\platform-tools;$env:Path"
# 只构建 Android 源集，避免 Windows 插件需要符号链接权限。
$stage="$env:LOCALAPPDATA\LitePlay\android-build"
$dest="$env:LOCALAPPDATA\LitePlay\apk"
New-Item -ItemType Directory -Force $stage,$dest | Out-Null
Push-Location $PSScriptRoot
try {
    Copy-Item pubspec.yaml,pubspec.lock -Destination $stage -Force
    foreach($dir in 'lib','android'){
        $source=(Resolve-Path $dir).Path
        foreach($file in Get-ChildItem -LiteralPath $source -File -Recurse -Force){
            $relative=[IO.Path]::GetRelativePath($source,$file.FullName)
            if($relative -match '(^|\\)(\.gradle|build|\.cxx|\.kotlin|\.idea)(\\|$)|\.iml$|local\.properties|\.jks$|keystore$|key\.properties|GeneratedPluginRegistrant.java'){continue}
            $path=Join-Path "$stage\$dir" $relative
            New-Item -ItemType Directory -Force (Split-Path $path -Parent) | Out-Null
            Copy-Item -LiteralPath $file.FullName -Destination $path -Force
        }
    }
    Set-Location $stage
    flutter pub get --enforce-lockfile
    # 分开运行 AOT 和 Gradle，避免两个编译器同时占用大量内存。
    flutter build apk --config-only --release --no-pub --target-platform android-arm,android-arm64
    $out='build/app/intermediates/flutter/release'
    flutter assemble --no-version-check --depfile "$out/flutter_build.d" --output "$out" `
        '-dTargetFile=lib/main.dart' '-dTargetPlatform=android' '-dBuildMode=release' `
        '-dTrackWidgetCreation=false' '-dAndroidArchs=android-arm android-arm64' '-dMinSdkVersion=24' `
        android_aot_bundle_release_android-arm android_aot_bundle_release_android-arm64
    foreach($abi in 'armeabi-v7a','arm64-v8a'){
        if(!(Test-Path -LiteralPath "$out/$abi/app.so")){throw "缺少 $abi AOT 产物"}
    }
    $env:GRADLE_OPTS='-Xmx64m -Xms16m -XX:+UseSerialGC -XX:ActiveProcessorCount=2'
    Set-Location android
    .\gradlew.bat --no-daemon --max-workers=1 '-Ptarget-platform=android-arm,android-arm64' `
        '-Pbase-application-name=android.app.Application' -x :app:compileFlutterBuildRelease :app:assembleRelease --console=plain
    Set-Location $stage
    $apk=(Resolve-Path build/app/outputs/flutter-apk/app-release.apk).Path
    $archive=[IO.Compression.ZipFile]::OpenRead($apk)
    try {
        foreach($abi in 'armeabi-v7a','arm64-v8a'){
            foreach($library in 'libapp.so','libflutter.so','libmpv.so','libmediakitandroidhelper.so'){
                if($archive.GetEntry("lib/$abi/$library").Length -lt 1024){throw "缺少 $abi/$library"}
            }
        }
        if($archive.Entries.FullName -match '^lib/x86'){throw '存在不完整的 x86 库'}
    } finally { $archive.Dispose() }
    & "$AndroidSdk\build-tools\36.0.0\apksigner.bat" verify $apk
    Copy-Item -LiteralPath $apk -Destination "$dest\LitePlay-android-test.apk" -Force
    Write-Output 'Android 手机和电视通用测试 APK 构建完成'
} finally { Pop-Location }
