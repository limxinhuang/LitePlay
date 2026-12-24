#Requires -Version 7.3
param([switch]$SkipBuild,[switch]$Hevc)
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
Push-Location $PSScriptRoot
$token=[guid]::NewGuid().ToString('N')
$work=Join-Path ([IO.Path]::GetTempPath()) "liteplay-$token"
$result="$work.txt"
$server=$null
$player=$null
try {
    if (!$SkipBuild) {
        flutter assemble --output=build/check '-dTargetPlatform=windows-x64' '-dBuildMode=release' '-dTargetFile=tool/playback_check.dart' release_bundle_windows-x64_assets
    }
    if ([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners().Port -contains 8080) {
        throw '请先关闭占用 8080 的服务'
    }
    $media=Join-Path $work 'media'
    $data=Join-Path $work 'data'
    $app=Join-Path $work 'client'
    New-Item -ItemType Directory -Path $media -Force | Out-Null
    Copy-Item -LiteralPath "$env:LOCALAPPDATA\LitePlay\client" -Destination $app -Recurse
    Copy-Item -LiteralPath build/check/windows/app.so -Destination "$app\data\app.so" -Force
    $sample=Join-Path $media "$token.mkv"
    if($Hevc){
        ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=1920x1080:rate=24' -t 30 -an -c:v libx265 -x265-params 'pools=3:frame-threads=2:log-level=error' -preset ultrafast -g 24 -pix_fmt yuv420p $sample
    } else {
        ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=640x360:rate=24' -t 30 -an -c:v libx264 -threads 2 -preset ultrafast -g 24 -pix_fmt yuv420p $sample
    }
    ffprobe -v error -show_entries 'stream=codec_name,width,height:format=format_name,duration' -of compact $sample
    $original=(Get-FileHash $sample).Hash
    $server=Start-Process -FilePath "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" -ArgumentList @('-media',('"{0}"' -f $media),'-data',('"{0}"' -f $data)) -WindowStyle Hidden -PassThru
    for($i=0;$i -lt 60;$i++){
        Start-Sleep -Milliseconds 200
        if($server.HasExited){throw '服务端启动失败'}
        try { $items=(Invoke-RestMethod 'http://127.0.0.1:8080/folders' -NoProxy -TimeoutSec 1).items } catch { continue }
        if($items.Count -eq 1 -and $items[0].name -eq "$token.mkv"){break}
    }
    if($i -eq 60){throw '无法确认临时服务'}
    $player=Start-Process -FilePath "$app\LitePlay.exe" -WorkingDirectory $app -ArgumentList $token -WindowStyle Hidden -PassThru
    if(!$player.WaitForExit(70000)){throw '客户端验证超时'}
    if($player.ExitCode -ne 0){ throw "客户端验证失败，退出码 $($player.ExitCode)" }
    if(!(Test-Path -LiteralPath $result) -or (Get-Content $result -Tail 1) -ne 'pass'){throw '未收到客户端验收结果'}
    $size=if($Hevc){'1920x1080'}else{'640x360'}
    if(!(Select-String -Path $result -SimpleMatch "decoded $size frame in memory" -Quiet)){throw '解码尺寸不符合预期'}
    if($original -ne (Get-FileHash $sample).Hash){throw '临时片源已改变'}
    Write-Output '临时样本哈希不变'
} finally {
    foreach($child in $player,$server){
        if($null -ne $child -and !$child.HasExited){$child.Kill();$child.WaitForExit()}
    }
    if(Test-Path -LiteralPath $result){Get-Content -LiteralPath $result;Remove-Item -LiteralPath $result}
    if((Test-Path -LiteralPath $work) -and (Resolve-Path -LiteralPath $work).Path -eq $work -and
        [IO.Path]::GetDirectoryName($work) -eq [IO.Path]::GetTempPath().TrimEnd('\','/') -and
        [IO.Path]::GetFileName($work) -eq "liteplay-$token"){
        Remove-Item -LiteralPath $work -Recurse -Force
    }
    Pop-Location
}
