# LitePlay

家庭视频库，包含 Go 服务端、Flutter Windows 客户端及 Android 手机和电视客户端。默认只监听 `127.0.0.1:8080`，可在可信家庭网络中启用设备配对。视频原文件直传，不提供转码或公网服务。

## 直接播放（本机已构建）

在 PowerShell 中启动服务，保持终端打开。

```powershell
& "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" -media "$HOME\projects\LitePlaySamples" -data "$env:LOCALAPPDATA\LitePlay\data"
```

按 Win+R 输入 `%LOCALAPPDATA%\LitePlay\client\LitePlay.exe` 并回车，或在第二个 PowerShell 窗口运行以下命令。保留程序旁的 DLL 和 data 文件夹。退出时先关闭播放器，再在服务终端按 Ctrl+C。

```powershell
& "$env:LOCALAPPDATA\LitePlay\client\LitePlay.exe"
```

- 进入文件夹后点击视频播放。按 Backspace 返回上一级，F5 刷新。继续观看卡片显示已保存位置，播放时默认回退 3 秒。可在首页右上角的播放设置中关闭，设置保存在用户本机。
- 空格播放或暂停，左右键前后跳转 10 秒，上下键调节音量，拖动底部进度条定位，Esc 保存并返回。播放期间每 5 秒提交进度，暂停、窗口失焦和正常退出时也会尝试保存。强制结束或断电可能丢失最后几秒。
- 如果其他会话先写入，旧窗口会提示冲突并停止保存。返回后重新打开视频即可读取最新进度。已完成的视频从头播放。客户端不记录本地观看历史。

## Android 手机和电视配对

**仅在自己管理的可信家庭网络启用。** 当前使用明文 HTTP，同一网络中的其他人可能看到媒体、配对码和设备凭据。不要连接公共 Wi-Fi，不要转发端口。应用不会调整防火墙或路由器。

1. Windows 上运行 `ipconfig` 找到连接家庭网络的网卡 IPv4 地址。停止原服务，在下面的命令中输入实际地址。只支持 10.x.x.x、172.16.x.x 至 172.31.x.x、192.168.x.x。不要填路由器地址。

```powershell
$ip = Read-Host '请输入电脑的家庭网络 IPv4 地址'
& "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" -media "$HOME\projects\LitePlaySamples" -data "$env:LOCALAPPDATA\LitePlay\data" -lan $ip
```

2. 将本机 `%LOCALAPPDATA%\LitePlay\apk\LitePlay-android-test.apk` 安装到自己的 Android 手机或电视。测试包支持 Android 7.0 及以上的 ARM32 和 ARM64 设备，使用本机调试签名，不用于应用商店分发。
3. 在**运行服务的终端**输入 `pair` 并回车。在 Android 客户端填写电脑 IPv4 地址、设备名称和六位码。每台设备单独生成新码，120 秒后过期，连续试错 5 次需重新生成。配对码请勿截图或分享。不要把终端输出重定向到日志。
4. 终端输入 `devices` 查看编号。输入例如 `revoke 2` 撤销编号 2。客户端可能还能播放已缓冲的内容。设备端选择“播放设置 → 忘记此服务器并重新配对”只清除本机凭据。服务端撤销记录在重启后仍有效。
5. 电视播放页用确认键播放或暂停，左右键跳转，上键打开音轨菜单，下键打开字幕菜单，返回键保存并退出播放。手机可点播放页右上角的音符和字幕图标。不同机型的按键映射和解码能力需实测。

不带 `-lan` 重启即可关闭局域网入口。Windows 桌面播放器继续使用回环地址。服务端不提供网络管理接口。详细协议见 [API](docs/API.md)。

### 从源码构建 Android 测试包

使用 Flutter 3.50.4、JDK 17、Android SDK 36、Build Tools 36.0.0 和 NDK 28.2.13676358。从项目根目录运行以下命令，SDK 路径不同时可指定脚本参数 `-FlutterRoot` 和 `-AndroidSdk`。

```powershell
pwsh -NoProfile -File .\client\build-android.ps1
```

脚本在 `%LOCALAPPDATA%\LitePlay\android-build` 中单独准备 Android 工程，避免在 Windows 上创建桌面插件符号链接。第一次构建需从 Flutter、Gradle、Maven 和播放器上游获取依赖。APK 和本机签名材料不进入 Git 仓库。Intel Mac 试运行步骤及实机验收清单见 [测试说明](docs/TESTING.md)。

## 从源码启动服务

以下命令在项目根目录的 PowerShell 中运行。本机已将 Go 1.26.12 解压到用户工具目录。第一行只调整当前终端的 PATH。其他机器可从 [Go 官方下载页](https://go.dev/dl/) 安装对应的 Windows amd64 工具链。首次构建需下载 `go.mod` 固定的依赖，SQLite 驱动为纯 Go 的 `modernc.org/sqlite v1.64.0`，无需安装 SQLite 服务或 C 编译器。

```powershell
$env:Path = "$HOME\tools\go1.26.12\go\bin;$env:Path"
Set-Location .\server
go version
go run . -media "$HOME\projects\LitePlaySamples" -data "$env:LOCALAPPDATA\LitePlay\data"
```

本机也可在任意目录直接运行已构建的程序。两种启动方式选一种，按 Ctrl+C 停止。

```powershell
& "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" -media "$HOME\projects\LitePlaySamples" -data "$env:LOCALAPPDATA\LitePlay\data"
```

另开终端检查服务。根地址没有网页。目录结果含个人文件名，请勿公开。

```powershell
Invoke-RestMethod http://127.0.0.1:8080/health
Invoke-RestMethod http://127.0.0.1:8080/folders | Select-Object -ExpandProperty items
```

- 媒体目录只读，数据目录自动创建，两者不能相同或相互嵌套。数据库 `liteplay.sqlite` 含相对文件名和观看进度，请保存在项目外的个人目录。
- 目录按需读取，先列文件夹，再按数字自然排序列视频。只使用服务返回的 ID。媒体根目录不可用时，健康检查返回 `media_available=false`，浏览和已知视频取流返回 503。已有进度仍可查询，重连无需重启。
- 同一媒体根目录和数据库下，未变化的文件重启后保留 ID。文件标识、大小或修改时间变更会使旧流地址失效，再次列目录时分配新 ID。改名不保证保留进度。未对整部影片做内容哈希。
- 进度单位为毫秒。首次写入使用 `expected_revision=0`。409 的 `current` 是当前记录，旧会话应停止上报。达到 95% 即完成，未开始和已完成视频不出现在继续观看中。详见 [HTTP 接口](docs/API.md)。

## 服务端自动验收

先停掉已有服务，确保 8080 空闲。从项目根目录打开 PowerShell 7 并执行以下命令。脚本只操作新建的临时目录，结束后停止测试进程并清理目录。

```powershell
$env:Path = "$HOME\tools\go1.26.12\go\bin;$env:Path"
Set-Location .\server
go test -count=1 -v ./...
go vet ./...
pwsh -NoProfile -File .\verify.ps1
```

[verify.ps1](server/verify.ps1) 自动构建程序，写入 16 个模拟字节，启动服务，确认 8080 只绑定回环地址，再从目录取首个视频 ID。它检查 `bytes=2-5` 的状态 206、`Content-Range` 和正文 `2345`，再写入 1395000/3150000 毫秒。强制结束测试进程并重新启动后，检查 ID、位置、时长、版本 1 和源文件哈希。任一步不符都会报错。

模拟字节只验证传输和持久化，无法证明视频可以解码。Windows 缺少创建符号链接权限时该用例会显示 SKIP，目录联接另有独立测试。实机验证计划见 [测试说明](docs/TESTING.md)。

## 服务端构建

在 `server` 下运行。交叉构建使用独立子进程，避免影响当前终端后续的 Go 命令。

```powershell
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\LitePlay\bin" | Out-Null
go build -trimpath -o "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" .
pwsh -NoProfile -Command '$env:GOOS="darwin"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"; go build -trimpath -o "$env:LOCALAPPDATA\LitePlay\bin\liteplay-darwin-amd64" .'
```

Intel Mac 目标使用 Go 1.26 系列，要求 macOS 12 Monterey 或更新系统。Go 1.27 将最低要求提升到 macOS 13，见 [Go 官方版本说明](https://go.dev/doc/go1.26#darwin)。部署前请核对 2015 MacBook Air 的系统版本。交叉构建没有验证 Mac 上的运行、USB 硬盘重连或连续播放。

## Windows 客户端构建与验收

本机已在用户工具目录安装 Flutter 3.50.4（Dart 3.14.4）和 LLVM-MinGW 20261215 UCRT x64。原生播放使用 media_kit、libmpv 和 ANGLE。标准 Flutter Windows 构建需要 Visual Studio 的“使用 C++ 的桌面开发”工作负载及符号链接权限。本机缺少这两项，已用 [便携构建脚本](client/build-portable.ps1) 完成构建，不需要启用开发者模式。脚本要求 PowerShell 7.3+、7-Zip 和 curl，使用 Flutter 自带的 Windows 引擎，临时编译副本及依赖缓存在 `%LOCALAPPDATA%\LitePlay\build`。首次构建需要联网。

从项目根目录运行，构建前关闭客户端。只改动 Dart 代码时可在构建命令末尾加 `-DartOnly`。

```powershell
$env:FLUTTER_ROOT = "$HOME\tools\flutter"
$env:Path = "$env:FLUTTER_ROOT\bin\cache\dart-sdk\bin;$env:FLUTTER_ROOT\bin;$env:Path"
Set-Location .\client
pwsh -NoProfile -File .\build-portable.ps1
flutter analyze --no-pub
flutter test --no-pub -r expanded
pwsh -NoProfile -File .\verify.ps1
pwsh -NoProfile -File .\verify.ps1 -Hevc -SkipBuild
```

[播放验收脚本](client/verify.ps1) 需要上述客户端、本机 `%LOCALAPPDATA%\LitePlay\bin\liteplay.exe` 服务端、FFmpeg、ffprobe 和空闲的 8080 端口。它在临时目录生成 30 秒无声 MKV，默认使用 H.264 640×360，`-Hevc` 使用 HEVC 1920×1080。脚本用单独的测试入口运行 Windows 原生播放页，检查内存解码帧、定时保存、跳转暂停、续播、冲突和源文件哈希。不会打开用户媒体目录。`-SkipBuild` 复用刚构建的验收入口。

其他 Windows 开发机可按 [Flutter 官方安装说明](https://docs.flutter.dev/install/manual) 配置 SDK，在具备 Visual Studio 和插件符号链接权限时，在 client 目录运行 `flutter pub get`、`flutter build windows --release`。这条标准构建路径尚未在本机验证。

## 后续开发

项目约定见 [AGENTS.md](AGENTS.md)，首次任务见 [FIRST_TASK.md](FIRST_TASK.md)，本轮记录见 [STATUS.md](STATUS.md)。继续开发时可使用以下指令。

> 读取 AGENTS.md、STATUS.md、docs/ROADMAP.md 和相关设计文档，复核上次结果，继续实现下一个未完成里程碑。实际运行测试并更新交接记录。缺少实机时注明待测项，继续推进可独立验证的部分。

实机阶段可在项目外的独立目录准备 MKV 和 Remux 测试片段，无需上传。macOS 部署和电视实测见[路线图](docs/ROADMAP.md)。
