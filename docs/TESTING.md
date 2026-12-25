# 验收
M1 自动化覆盖中文和空格、第 2 集与第 10 集、子目录、未知 ID、越界及链接逃逸。用已知字节验证完整 GET、HEAD、首尾 Range、206、416 和响应长度。模拟大文件随机读取。保存 1395000/3150000 毫秒进度，重启后仍为 1395000。测试旧版本拒绝、合法回退、完成阈值、盘离线保留记录。断言源文件字节未改变。
实机阶段用自己的短样本。电视播到 23:15 暂停，手机续播约 23:12，随后切 iPad、电脑。测试断网、旧设备延迟回写、进程重启、未配对拒绝、设备撤销。分别记录 H.264、HEVC、DTS、PGS 的表现和不支持项。记录设备型号、系统、片源编码与错误，避免公开个人目录。

## M3 验收补充

1. 先在回环测试环境验证配对限次、过期、并发兑换、授权后 Range、跨会话写入、重启保持及撤销。未指定 `-lan` 时应只有回环监听。
2. 使用独立的临时媒体目录和数据目录。手机与电视各使用一次独立配对码。在服务端查看两个不同的设备编号。不要保存或截图配对码和凭据。
3. 同一部临时测试视频在一端暂停后，在另一端重新打开应回退约 3 秒。两个会话同时播放时，旧版本收到 409 后显示提示并停止写入。
4. 电视验证方向键焦点、确认暂停、左右跳转、上键音轨、下键字幕、返回保存。分别记录内嵌音轨和字幕是否能切换、是否实际发声或显示。
5. 撤销其中一个编号，确认其后续目录与取流请求被拒，另一设备仍可访问。重启服务后重复验证。断开 Wi-Fi 后核对离线提示，恢复后重新连接。

### Intel Mac 试运行

在目标电脑执行 `sw_vers -productVersion` 和 `uname -m` 确认 macOS 12 或更高版本、x86_64。将本机交叉构建的 `liteplay-darwin-amd64` 复制到用户程序目录，核对文件校验值。仅在 Mac 本地用临时目录试运行。

```sh
work="$(mktemp -d)"
mkdir "$work/media"
printf '0123456789abcdef' > "$work/media/sample.mkv"
chmod u+x ./liteplay-darwin-amd64
./liteplay-darwin-amd64 -media "$work/media" -data "$work/data"
```

另开终端执行 `curl -fsS http://127.0.0.1:8080/health` 和 `curl -fsS http://127.0.0.1:8080/folders`。模拟文件只验证服务启动和目录读取。确认本机访问后再按 README 指定私网地址测试配对，无需设置开机服务。

## M4 自动验收

Windows 需要 Go、FFmpeg 和 ffprobe。测试样本使用合成画面与静音输入，不读取家庭片源。Go 测试会在缺少 FFmpeg 时跳过媒体用例。浏览器验收另需 Node.js、本机 Chrome、Playwright 和测试用 hls.js。下面从项目根目录运行，测试依赖放在用户目录中。先确保 8080 空闲。

```powershell
$env:Path = "$HOME\tools\go1.26.12\go\bin;$env:Path"
$tools = "$env:LOCALAPPDATA\LitePlay\web-tests"
npm.cmd install --prefix $tools --no-fund --no-audit playwright@1.62.1 hls.js@1.7.5
$env:NODE_PATH = "$tools\node_modules"
node "$env:NODE_PATH\playwright\cli.js" install webkit
Set-Location server
$env:LITEPLAY_BROWSER_TEST = '1'
go test -count=1 -v ./...
go vet ./...
node --check web/app.js
node verify-web.cjs --hls
node verify-web.cjs --webkit
```

- 浏览器配对测试使用独立的回环端口与真实 Chrome Cookie，验证刷新后仍能取流、保存进度、撤销后拒绝访问。默认不设置 `LITEPLAY_BROWSER_TEST` 时跳过此用例。
- Go 媒体验收生成 H.264、HEVC 的 MKV，检验点播列表、音频编码、字幕、输入文件身份、输出限制，并按顺序对比原片和分片的所有解码帧。静音音轨可验证格式转换，无法验证听感和音画同步。
- Chrome 与 Windows WebKit 打开实际服务网页，检查目录触控、直放、进度、冲突和窄屏布局。Chrome 的 `--hls` 另在独立测试页用 hls.js 验证跨分片播放、来回跳转和 WebVTT 提示。正式网页不加载 hls.js。Windows WebKit 的媒体实现与 iPad Safari 有差异。
- Windows 或 Intel Mac 试运行时，先确认使用的 FFmpeg 和 ffprobe 都有 fd 输入协议，并且能从服务进程的 PATH 找到。网页运行无需 Node.js。

### iPad 自测

1. 在可信 Wi-Fi 下按 README 配对，记录机型、iPadOS 与 Safari 版本。先用临时目录中的短 H.264 / AAC MP4 检查有声直放、全屏、拖动与锁屏恢复。
2. 用 MKV 检查 H.264 及 HEVC。记录首帧等待时间、跨分片是否有停顿、拖动到十几分钟后的误差、音画同步、切换音轨及 ASS 字幕。用含 PGS 的片段确认提示。记录家庭硬盘首次读取及大码率分片的耗时。
3. 电视在 23:15 暂停，iPad 打开同一条记录应从约 23:12 开始。在 iPad 另选位置退出，电脑再打开。关闭回退后应从保存位置继续。检查两端同时保存时旧会话提示冲突，撤销配对后后续请求被拒绝。
4. 断开 Wi-Fi 并重连，测试切换标签、后台、手动返回与自动连播。若 Safari 阻止自动播放，手动点击播放。记录首个失败步骤和编码信息，避免在公开问题中粘贴文件名、播放记录、配对码或 Cookie。
