# LitePlay 在 Intel Mac 上的部署与验收

## 先分清运行机和构建机

| 目标 | 环境 | 产物 |
| --- | --- | --- |
| 2015 年 Intel MacBook Air 服务端 | macOS 12.x，x86_64。直接运行交叉构建的程序，无需 Xcode、Go 或 SQLite 服务 | `liteplay-darwin-amd64` |
| Mac 服务端独立稳定性验收 | 同上，使用临时目录和随机回环端口 | `liteplay-soak-darwin-amd64` |
| 原生 Mac 播放器 | 在可运行 Flutter 3.50.4、Xcode 和 CocoaPods 的 Mac 上构建。项目最低部署目标为 12.0，需逐个验证 Intel 架构和依赖最低版本 | `LitePlay.app`，需在 Mac 编译 |
| 免编译方式 | 运行服务后在本机 Safari 打开 `http://127.0.0.1:8080/` | 服务内置网页 |

系统版本和处理器用 `sw_vers -productVersion`、`uname -m` 核对。Go 服务端沿用项目的 1.26.12 工具链。不要把编译 Flutter 所需的新版 macOS 与服务端的最低系统版本混为一谈。参考 [Go 1.26 的 Darwin 目标](https://go.dev/doc/go1.26#darwin)、[Flutter 构建环境](https://docs.flutter.dev/platform-integration/macos/setup) 与 [macOS 构建及沙盒说明](https://docs.flutter.dev/platform-integration/macos/building)。

## 在家先做独立验证

把 Mac 测试包解压到本机 SSD，打开终端进入解压目录。先核对文件来源，执行 `shasum -a 256 -c SHA256SUMS.txt`。以下命令只针对自己构建或已确认来源的测试程序。若系统阻止运行，请记录提示，保留系统安全设置。

```bash
chmod u+x ./liteplay-darwin-amd64 ./liteplay-soak-darwin-amd64
./liteplay-soak-darwin-amd64 -test.v -test.run '^TestReconnectSoak$'
```

快速检查通过后，可按需执行下方长测。保持电脑唤醒。测试只在系统临时目录生成 1 MiB 模拟数据及临时 SQLite，按约每秒一轮发起四路带授权的随机 Range 读取和一次进度写入。每十轮模拟掉盘、重接和过期进度冲突，结束时重开数据库，核对进度和源字节。成功时最后显示 PASS。输出中的 heap 是 Go 堆采样，不是整机内存占用。它不能验证硬盘供电、实际影片解码、Wi-Fi 或持续转音频时的温度。

```bash
LITEPLAY_SOAK=8h ./liteplay-soak-darwin-amd64 -test.v -test.run '^TestReconnectSoak$' -test.timeout 9h
```

## 启动与保留历史

1. 先停止旧服务。把验证过的服务程序放在用户应用目录，例如 `$HOME/Applications/LitePlayServer/liteplay-darwin-amd64`。为避免误覆盖，保留旧版本供回退。
2. 继续使用已有媒体库时，保持 `-media` 的实际路径和 `-data` 两者不变。数据库和缓存放在内置盘。更新前在服务完全停止时备份整个数据目录。不要把测试数据库与正式库混用。
3. 原家庭测试包的媒体目录是原解压目录下的 `Samples`，数据目录是 `$HOME/Library/Application Support/LitePlay/HomeTest-1b052b6`。若要保留当时的配对和播放进度，请指向这两个原目录。新建的正式库需单独配对。
4. 新库先按下面的示例运行，替换外接盘和文件夹名。先在本机检查网页、目录与拖动。示例仅监听回环地址。要用网页播放 MKV，另需在服务环境 PATH 中准备支持 fd 输入的 FFmpeg 与 ffprobe。参见 README。

```bash
bin="$HOME/Applications/LitePlayServer/liteplay-darwin-amd64"
media="/Volumes/家庭硬盘/Movies"
data="$HOME/Library/Application Support/LitePlay/Server"
"$bin" -media "$media" -data "$data"
```

在另一个终端执行 `curl -fsS http://127.0.0.1:8080/health`。媒体盘离线时服务仍可启动，正常响应中 `media_available` 为 false。仅在可信家庭网络中，停止上述前台进程后追加 `-lan 电脑的私网IPv4`，用 `pair`、`devices`、`revoke 编号` 管理设备。HTTP 不加密，不向公网映射端口。

### 外接盘重连与卷校验

服务每次浏览及取流都会重新打开媒体根目录。在 macOS 的 `/Volumes/卷名/...` 下还会核对挂载信息，拒绝卸载后落在系统盘上的空占位目录。无法读取时不扫描、清空或重建旧进度。接回同一磁盘和原路径后，新请求自动恢复。原生客户端在目录收到 503 后每 5 秒重试，成功即停止。播放中断时，等盘就绪后返回目录重新打开。网页可点刷新。不同挂载路径、文件被替换或底层文件标识变化时不能保证复用 ID。若系统将卷名改为带数字后缀的新路径，请先核对挂载情况，程序不会猜测其他目录。

若担心接入同名硬盘，可使用磁盘工具查看目标卷的 UUID，或在挂载后执行以下命令。仅使用 VolumeUUID，不能使用磁盘序列号或分区名。

```bash
diskutil info -plist "/Volumes/家庭硬盘" | plutil -extract VolumeUUID raw -o - -
```

在前台命令或下方 plist 中显式追加 `-volume-uuid` 和该值。仅支持 macOS 外接卷及标准 UUID 格式。查询超时、UUID 不符或系统未提供该字段时按离线处理。按挂载身份缓存成功结果最多 3 秒，发现断开后清除缓存。若文件系统不提供 UUID，省略参数，保持原挂载路径并自行核对磁盘。该选项用于降低误接风险。

## 可选的用户级 LaunchAgent

仓库仅提供 [配置样例](../deploy/macos/dev.liteplay.server.plist)。未安装、加载或修改任何服务。它在指定用户登录后运行，注销后退出，意外失败时由 launchd 尝试重启。它不会阻止合盖休眠，也不会在登录前运行。参考 [Apple 的 launchd 说明](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html)。

- 确认前台试运行成功、设备已配对后再使用。复制样例到个人临时位置编辑，替换所有 REPLACE_ME 和 REPLACE_VOLUME。用绝对路径，不使用波浪号或 shell 变量。每个参数独占一个 string，带空格的路径不用额外引号，XML 中的 & 要写成 &amp;。
- 默认不开放局域网。按需在 ProgramArguments 数组结束前增加 `<string>-lan</string>` 和独立的私网 IPv4 字符串。可用同样方法配置卷 UUID。确认 FFmpeg 实际安装目录在 EnvironmentVariables 的 PATH 中，launchd 不读取个人 shell 配置。
- 示例不写标准输出或错误日志。没有交互终端时无法执行配对或撤销。需要管理时先手动卸载该任务，再用完全相同的库、数据目录及网络参数在前台操作，结束前台服务后再加载。只运行一个实例。
- 如需启用，由用户手动把已编辑、校验过的配置放到 `~/Library/LaunchAgents/dev.liteplay.server.plist`，确认未覆盖其他配置。不要使用 sudo。以下命令分步执行。

```bash
agent="$HOME/Library/LaunchAgents/dev.liteplay.server.plist"
plutil -lint "$agent"
grep REPLACE_ "$agent"    # 如有输出，先完成路径替换
launchctl bootstrap "gui/$(id -u)" "$agent"
curl -fsS http://127.0.0.1:8080/health
```

手动停止时执行 `launchctl bootout "gui/$(id -u)" "$agent"`。需要取消登录启动时，停用后将自己的该配置移出 LaunchAgents 目录。服务收到 SIGTERM 或 Ctrl+C 会停止接受新连接，最多等待 5 秒处理在途请求。若前台能读取而后台显示离线，检查当前用户对外接盘的系统访问授权、实际挂载名及程序路径，不要直接授予整盘访问权限。

## 构建与验证 macOS 原生客户端

在具备完整开发环境的 Mac 上，从项目根目录执行。构建脚本使用现有 Xcode、Flutter 3.50.4、Dart 3.14.4、CocoaPods 及锁定的 [media_kit macOS 播放组件](https://pub.dev/packages/media_kit_libs_macos_video)，首次编译需联网下载播放器原生框架。脚本检查主程序和内嵌框架的 x86_64 切片与最低系统版本。不能把仅含 arm64 的应用交给 Intel 电脑。

```bash
flutter doctor -v
bash client/build-macos.sh
```

产物为 `client/build/macos/Build/Products/Release/LitePlay.app`。这是本地开发构建，不附带发布证书或公证。实际分发前应核对签名及公证。启动后默认访问本机服务，通过“播放设置 → 连接其他家庭服务器”使用私网 IPv4 和配对码。凭据使用登录钥匙串，回退偏好使用 UserDefaults。选择忘记时仅清除本机凭据。⌘R 刷新，⌘← 返回上一级，空格暂停，左右键跳转，上下键调节音量，Esc 保存并返回。

构建机上的已知样本自动验收使用单独的 Profile 入口。确保 8080 空闲并准备 FFmpeg、服务端可执行程序。脚本生成临时 H.264 MKV 并驱动 Flutter 实际播放页，结束后清理本次临时目录。若 Apple Silicon 构建机不能运行 Intel 服务程序，可传入在构建机上用 Go 构建的本机版本。

```bash
bash client/verify-macos.sh "$HOME/Applications/LitePlayServer/liteplay-darwin-amd64"
```

还应在目标机手动核对首帧、音轨、字幕、退出保存和恢复配对。完整清单见 [M5 验收](TESTING.md)。
