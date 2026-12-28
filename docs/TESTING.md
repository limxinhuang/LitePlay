# 验收
M1 自动化覆盖中文和空格、第 2 集与第 10 集、子目录、未知 ID、越界及链接逃逸。用已知字节验证完整 GET、HEAD、首尾 Range、206、416 和响应长度。模拟大文件随机读取。保存 1395000/3150000 毫秒进度，重启后仍为 1395000。测试旧版本拒绝、合法回退、完成阈值、盘离线保留记录。断言源文件字节未改变。
实机阶段用自己的短样本。电视播到 23:15 暂停，手机续播约 23:12，随后切 iPad、电脑。测试断网、旧设备延迟回写、进程重启、未配对拒绝、设备撤销。分别记录 H.264、HEVC、DTS、PGS 的表现和不支持项。记录设备型号、系统、片源编码与错误，避免公开个人目录。

## M3 验收补充

1. 先在回环测试环境验证配对限次、过期、并发兑换、授权后 Range、跨会话写入、重启保持及撤销。未指定 `-lan` 时应只有回环监听。
2. 使用独立的临时媒体目录和数据目录。手机与电视各使用一次独立配对码。在服务端查看两个不同的设备编号。不要保存或截图配对码和凭据。
3. 同一部临时测试视频在一端暂停后，在另一端重新打开应回退约 3 秒。两个会话同时播放时，旧版本收到 409 后显示提示并停止写入。
4. 电视验证方向键焦点、确认暂停、左右跳转、上键音轨、下键字幕、返回保存。分别记录内嵌音轨和字幕是否能切换、是否实际发声或显示。
5. 撤销其中一个编号，确认其后续目录与取流请求被拒，另一设备仍可访问。重启服务后重复验证。断开 Wi-Fi 后核对离线提示，恢复后重新连接。

### Android 0.5.3 遥控、触摸与亮屏回归

在 client 目录执行 `flutter test --no-pub -r expanded` 及 `flutter analyze --no-pub`。用 `pwsh -NoProfile -File .\build-android.ps1` 构建两种 ARM 架构的通用 APK。组件测试使用模拟网络、播放器和设备通道。实机另按以下步骤检查。

1. 在已配对的电视和手机上直接覆盖安装，不卸载旧版。确认原有服务和配对可用。测试只使用临时样本。
2. 电视冷启动后确认选中框可见。连续按上下键，检查焦点与滚动。进入子目录后用左键及系统返回键分别退回，检查原位置。测试顶部设置、继续观看横向选择、空目录、断网重连和播放后返回。播放页按确认、左右跳转及上下选择音轨字幕。记录是没有选中框、选中框不动还是确认无响应。
3. 手机单击显示和隐藏控制栏，双击暂停和继续。横滑查看目标时间，松手才跳转。向片头和片尾滑动检查限位，再拖动进度条，确认不会触发画面手势。
4. 使用有声测试样本。先用机身键把系统媒体音量调到约 60%，在右半屏向上滑，确认媒体音量能超过原档位。用机身键调低后再次纵滑，核对新起点和系统音量面板。检查扬声器、耳机和系统限音时的显示。退出播放器后应保留媒体音量，恢复原窗口亮度。
5. 手机点全屏，核对横屏、系统栏、画面比例和连续播放。返回一次退出全屏，再返回退出播放器。重进时检查续播位置。反馈时提供机型、系统版本、客户端版本、操作顺序和现象，隐去配对码、个人目录和观看记录。
6. 手机使用时长超过当前自动息屏时间的测试视频。普通播放与横屏全屏下各等待超过系统自动息屏时间，期间不触摸屏幕，确认控制栏隐藏后视频仍在亮屏播放。暂停并等待，确认能自动息屏。恢复播放后再分别检查播完、返回目录、切后台和手动锁屏。

组件测试 `flutter test --no-pub test/screen_awake_test.dart` 使用真实 Video 组件和模拟播放事件、亮屏接口，验证播放状态和生命周期触发的亮屏请求。手机系统是否执行请求仍需实机确认。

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

## M5 稳定性与 Mac 验收

### 在开发电脑复测

Go 1.26.12 已加入当前终端 PATH 时，进入 server 执行。快速回归无需设置 LITEPLAY_SOAK。长测子进程结束后不保留该环境变量，避免影响下一次正常单测。

```powershell
go test -v -count=1 -run 'TestVolumeGuard|TestReconnectSoak|TestGracefulShutdown|TestOffline' .
pwsh -NoProfile -Command '$env:LITEPLAY_SOAK="5m"; go test -run TestReconnectSoak -v -count=1 -timeout 8m .'
```

在已安装兼容的 C 编译器且启用 CGO 的开发环境可追加 `-race`。在 client 下运行 `flutter test --no-pub -r expanded` 验证 Mac 的默认连接与凭据恢复流程、断盘后重试，以及原生播放器的进度与冲突处理。钥匙串交互使用模拟通道。

- TestReconnectSoak 用随机回环端口、真实 HTTP 监听器和临时 SQLite，启动时故意缺盘，然后创建模拟文件。每轮并发四次 64 KiB 随机读取并写一次进度，检查版本递增，每十轮用过期版本验证 409。第一次及每十轮重命名临时目录模拟卸载，必须看到健康检查离线、目录和取流返回 503、原有进度可读。接回后 ID 必须一致。退出后重开数据库，核对最后版本和样本哈希。
- TestGracefulShutdown 保持一个在途请求，取消服务后检查客户端仍收到完整响应。TestVolumeGuard 以模拟卷信息检查系统盘占位目录、不同 UUID、查询失败和缓存过期。只有 Mac 实机能核对实际磁盘工具和文件系统表现。
- 在独立空闲机运行长测，并记录耗时、轮数、最长非媒体请求等待响应头时间、堆内存、协程数及失败轮次。测试程序的请求超时为 8 秒。不要把超时或未完成的轮次计为通过。服务主程序与测试程序都不需要写入真实媒体目录。

### 在 Mac 验收

参照 [Mac 操作说明](MACOS.md)。使用家用测试包或在临时目录生成的样本。对外反馈只提供设备型号、系统大版本、编码和脱敏后的现象。

1. 先对两个可执行文件运行 `file` 和 `shasum -a 256`，确认是 x86_64 及预期版本。分别完成快速检查和 8 小时稳定性检查，记录首尾内存和异常。长测不会真实拔插硬盘。
2. 把独立测试目录放在外接测试卷，数据库放内置盘的临时目录。服务启动前保持外接盘离线，检查 `/health` 仍可访问且 `media_available=false`。挂载后浏览样本，播放、暂停、返回并记下进度。使用 Finder 正常推出，确认退出成功后再断开硬盘。不得强制拔盘。尝试接入同名不同 UUID 的测试卷时，启用固定 UUID 的服务应保持离线。
3. 重新挂载到原路径后，核对当前目录自动恢复、ID 与版本不变、上次位置可续播。重复三次，重启服务后再检查。播放中断时返回目录重新打开，不要求播放连接跨卸载自行延续。
4. 在有 Xcode 的 Mac 执行 `bash client/build-macos.sh` 及 `bash client/verify-macos.sh /绝对路径/服务端程序`。先核对 Intel 切片和最低版本，再实测 H.264 / HEVC、字幕与音轨、暂停、关闭窗口、⌘Q、重新启动及钥匙串恢复。确认远端模式的上下键仍能调节音量。
5. 如用户选择手动加载 LaunchAgent，在登录、网络延迟就绪、无盘启动、异常退出和手动停止后分别检查监听范围与重启行为。实际 24 小时运行应检查空闲与连续取流的温度、进程内存、磁盘空间以及休眠唤醒。未验证前不能据短测判断长期稳定性。

## M7 管理中心验证

在 server 下运行 `go test -count=1 -v -run TestAdminBoundary .`。在有 Node、Playwright 和 Chrome 的环境设置 `LITEPLAY_BROWSER_TEST=1`，运行 `go test -count=1 -v -run TestAdminBrowser .`。设置 `LITEPLAY_ADMIN_WEBKIT=1` 可切换到已安装的 Playwright WebKit。用临时回环服务与样例设备验证登录、刷新、320 至 900 像素宽布局、作废和生成配对码、新设备取流授权、搜索、重命名、取消和确认撤销、退出。可选的 `LITEPLAY_ADMIN_PREVIEW` 指向已创建的临时目录，保存登录前和已登录页面截图。

实机先在临时库中用树莓派同用户 `./liteplay ctl admin` 登录。移动浏览器中检查复制的 IPv4 不含端口，配对、刷新、登出、管理和播放身份隔离。用外接测试盘正常卸载，点击刷新查看离线状态，再挂回原位置检查容量。对照 `df` 时注意页面显示全卷空间，使用十进制单位。打开、手动刷新或切换共享目录时会请求磁盘容量。

## M8 监控和共享目录验证

1. 在 server 下运行 `go test -count=1 -v -run 'TestAdminBoundary|TestCatalog|TestPlaybackMetrics|TestPiTelemetry|TestSMARTParsing' .`。后两项在 Linux 运行，用固定输入验证欠压位和 SMART 结果，另检查主机 /proc 读数。复跑 M7 浏览器用例，覆盖目录选择和恢复、递归统计、实际取流后的活跃数和速率，以及移动布局。
2. 在树莓派临时库创建两个样本子目录，配对后切换目录并重启服务。验证旧目录 ID 无法发起新流，进度按目录隐藏和恢复，已配对设备仍可用。核对手动统计、取消、目录缺失提示和恢复，检查媒体样本散列未变。
3. 在手机、电视上分开和同时播放合成样本，对照 15 秒活跃窗口、5 秒速率与 30 秒曲线，退出后等待数据回落。检查管理页切后台后暂停轮询。用 `vcgencmd get_throttled` 核对电源标记，观察 Wi-Fi 卡顿、硬盘起转和 USB 重置日志。
4. 仅对授权的测试盘按[树莓派指南](RASPBERRY_PI.md)检查 UUID、权限不足、休眠、SMART 透传与快照时间。核实无工具或读数时不显示健康通过，不为测试更改任何系统服务。

## M9 多目录验证

1. 在 server 目录执行 `go test -count=1 -v -run 'TestSources|TestCatalog|TestAdminBoundary' .`。验证空库启动、拒绝非法和父子重复路径、跨层级与同名入口、旧 ID 拦截、移除及重新加入后的续播、部分离线和重启。按 M7 环境复跑 TestAdminBrowser，检查手机勾选、进入下级、返回、移除、清空后取消、保存扫描及刷新。
2. 用独立临时目录及包内合成样本创建三个任意路径，例如 `A`、`B/C` 和 `B/D`。用该临时目录作为 `-media`，新数据目录启动并加 `-shared-only`。手机和电视应先看到空库。勾选 A 和 C 后确认只有这两个入口、视频总数和大小准确，D 及媒体根下其他内容不可见。
3. 保持媒体根和数据路径重启，检查手机和电视可分别进入目录、播放、续播。移除 A 后验证新取流请求被拒绝，重新加入时检查进度。停止全部共享，刷新应为空库。对照测试文件散列，确认影片未改动。
