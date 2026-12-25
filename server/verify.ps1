#Requires -Version 7.0
# 全部文件均在本次创建的临时目录内。仅停止本脚本启动的子进程。
$ErrorActionPreference = 'Stop'
$base = 'http://127.0.0.1:8080'
$work = Join-Path ([IO.Path]::GetTempPath()) ("LitePlay-" + [guid]::NewGuid())
$media = Join-Path $work 'media'
$data = Join-Path $work 'data'
$exe = Join-Path $work 'liteplay.exe'
$sample = Join-Path $media '第 2 集.mkv'
$bytes = [Text.Encoding]::ASCII.GetBytes('0123456789abcdef')
$child = $null

function Start-LitePlayCheck {
    $process = Start-Process -FilePath $exe -ArgumentList @('-media', ('"{0}"' -f $media), '-data', ('"{0}"' -f $data)) -WindowStyle Hidden -PassThru
    try {
        for ($i = 0; $i -lt 100; $i++) {
            Start-Sleep -Milliseconds 150
            if ($process.HasExited) { throw '进程提前退出，请检查端口和目录' }
            try {
                $health = Invoke-RestMethod "$base/health" -TimeoutSec 2 -NoProxy
            } catch { continue }
            if ($health.media_available -and !$process.HasExited) {
                $listeners = [Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners()
                $bound = @($listeners | Where-Object Port -eq 8080)
                if ($bound.Count -ne 1 -or $bound[0].Address.ToString() -ne '127.0.0.1') {
                    throw '服务未按预期仅监听 127.0.0.1:8080'
                }
                return $process
            }
        }
        throw '服务启动超时'
    } catch {
        if (!$process.HasExited) { $process.Kill(); $process.WaitForExit() }
        throw
    }
}

function Stop-LitePlayCheck($process) {
    if ($null -ne $process -and !$process.HasExited) {
        $process.Kill()
        $process.WaitForExit()
    }
}

function Get-LitePlayFirstVideo {
    $listing = Invoke-RestMethod "$base/folders" -NoProxy
    $video = $listing.items | Where-Object kind -eq 'video' | Select-Object -First 1
    if (!$video.id) { throw '没有找到模拟视频' }
    return $video.id
}

Push-Location $PSScriptRoot
try {
    if ([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners().Port -contains 8080) {
        throw '端口 8080 正在使用，请先关闭已有监听程序'
    }
    New-Item -ItemType Directory -Path $media -Force | Out-Null
    [IO.File]::WriteAllBytes($sample, $bytes)
    $before = (Get-FileHash -LiteralPath $sample).Hash
    go build -trimpath -o $exe .
    if ($LASTEXITCODE -ne 0) { throw '构建失败' }

    $child = Start-LitePlayCheck
    Write-Output '已确认仅在 127.0.0.1:8080 提供服务'
    $id = Get-LitePlayFirstVideo
    $part = Invoke-WebRequest "$base/stream/$id" -Headers @{Range='bytes=2-5'} -NoProxy
    if ($part.StatusCode -ne 206 -or $part.Headers['Content-Range'][0] -ne 'bytes 2-5/16' -or
        [Text.Encoding]::ASCII.GetString($part.Content) -ne '2345') { throw '部分读取失败' }
    Write-Output '206 和指定范围的 4 个字节验证通过'

    $body = @{position_ms=1395000; duration_ms=3150000; expected_revision=0} | ConvertTo-Json
    $saved = Invoke-RestMethod "$base/progress/$id" -Method Put -ContentType 'application/json' -Body $body -NoProxy
    if ($saved.revision -ne 1 -or $saved.position_ms -ne 1395000) { throw '保存失败' }
    Stop-LitePlayCheck $child
    $child = Start-LitePlayCheck
    if ((Get-LitePlayFirstVideo) -ne $id) { throw '重启后 ID 变化' }
    $record = Invoke-RestMethod "$base/progress/$id" -NoProxy
    if ($record.position_ms -ne 1395000 -or $record.duration_ms -ne 3150000 -or $record.revision -ne 1) {
        throw '重启恢复失败'
    }
    if ((Get-FileHash -LiteralPath $sample).Hash -ne $before) { throw '样本已改变' }
    Write-Output '重启后 ID 未变，进度 1395000/3150000 ms，版本 1，源文件校验通过'
} finally {
    Stop-LitePlayCheck $child
    Pop-Location
    $full = [IO.Path]::GetFullPath($work)
    if ((Test-Path -LiteralPath $full) -and
        [IO.Path]::GetDirectoryName($full) -eq [IO.Path]::GetTempPath().TrimEnd('\','/') -and
        [IO.Path]::GetFileName($full) -match '^LitePlay-[0-9a-f-]{36}$') {
        # Windows 进程退出后可执行文件有时仍被短暂占用。
        for ($attempt = 0; $attempt -lt 8; $attempt++) {
            try {
                Remove-Item -LiteralPath $full -Recurse -Force -ErrorAction Stop
                break
            } catch {
                if ($attempt -eq 7) { throw }
                Start-Sleep -Milliseconds 300
            }
        }
    }
}
