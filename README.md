# LitePlay

LitePlay 是运行在家庭媒体盘上的视频库。树莓派常驻版提供网页管理、原画直传和可选的离线转码。Windows 合并应用支持播放和文件搬移，Android 支持家庭直连与远程播放。另有 macOS 客户端工程和 iPad Safari 网页播放器。

| 你想做什么 | 从这里开始 |
| --- | --- |
| 接手开发或交给其他 AI | [开发交接指南](docs/AI_HANDOFF.md) · [最新开发记录](STATUS.md) |
| 给已有树莓派升级 | [升级步骤](docs/DEPLOYMENT.md#已有设备升级) · [验收清单](docs/DEPLOYMENT.md#升级验收) |
| 搭建开发环境 | [从零开始开发与验证](docs/DEPLOYMENT.md#全新开发环境) · [构建机准备](docs/DEPLOYMENT.md#构建机准备) |
| 从零部署 | [首次安装](docs/DEPLOYMENT.md#首次安装) · [配对客户端](docs/DEPLOYMENT.md#连接客户端) |
| 维护外网访问 | [远程播放](docs/DEPLOYMENT.md#远程播放) · [中转维护](docs/DEPLOYMENT.md#中转维护) |

当前发行基线为树莓派 2012、Windows 0.10.1 和 Android 0.9.1。下文带 M 编号的章节保留阶段背景，常驻版安装和升级以[部署指南](docs/DEPLOYMENT.md)为准。

## 构建和发布

在已配置工具链的 Windows 上，从项目根目录运行 `python build.py`。默认按顺序构建 Windows 合并应用、Android 手机电视通用 APK、树莓派 64 位常驻版和 Linux x64 公网中转。每端成功后独立替换 `releases/` 中自己的包，清理同类旧版本并更新 `SHA256SUMS`。如果中途失败，已发布的端保留新包。重新构建失败的端即可。该目录不进 Git，命令不会部署或同步到设备。

| 单独构建 | 输出 |
| --- | --- |
| `python build.py windows` | `Windows/LitePlay.exe` |
| `python build.py android` | `Android/LitePlay-版本号-android.apk` |
| `python build.py pi` | `RaspberryPi/install-liteplay.sh` 和同版 `.lpu` |
| `python build.py relay` | `Relay/LitePlay-Relay-linux-x64.tar.gz`，不包含私有配置 |

需要 Python 3.10+ 和 cryptography、PowerShell 7.3+、Go 1.26.12、Flutter、LLVM-MinGW、Android SDK 等对应工具链。Windows 合并版默认从 `%LOCALAPPDATA%\LitePlay\relay-address.txt` 读取一行中转 IPv4 和端口，缺失时停止。可用 `pwsh -File move_ui/build-portable.ps1 -RelayAddressFile <地址文件>` 指定。应用包含地址，请勿公开分发。覆盖前请退出从发布目录启动的应用。

树莓派使用项目外已有的签名密钥。默认从本地发布包中最大的构建号递增，最低从 2006 开始。首次在新环境发布时，用 `python build.py pi --number 号码` 显式指定比已部署版本更高的构建号。需要在 Mac 上单独运行 `bash client/build-macos.sh` 构建 macOS 客户端。

## 远程播放用的 1080p 副本

1. 旧树莓派在「设置 → 系统设置 → 版本更新」上传 `LitePlay-2012.lpu`。Windows 用 0.10.1，Android 用 0.9.1。保留现有配对和中转。
2. 在「设置 → 文件共享」确认已开启可写共享，再打开「设置 → 视频转码」。如提示缺少 FFmpeg，可在网页确认从树莓派系统软件源安装。需要 ffmpeg 和 ffprobe 支持 fd 输入。安装失败时检查软件源和网络。转码未开启时仍可播放原片。
3. 确认移动硬盘空间后点「开启自动转码」。默认一部影片生成一份最高 1080p、目标总码率 4 Mbps 的 H.264 / AAC MP4，最高 30 帧/秒。720p 和 480p 可作为替代设置。低分辨率片源不放大，低码率或 HDR 片源跳过。副本保留第一条音轨，其他音轨和字幕请切回原画。
4. 空闲时每约 3 分钟扫描一次，长任务结束后补扫。队列一次处理一部，播放和 LitePlay 搬移分块上传时让出资源。暂停时保留运行中的编码进程。服务重启后已完成的副本可复用，未完成影片从头转码。优先尝试树莓派硬件编码，失败后改用低优先级软件编码。速度取决于系统驱动、片源和散热。
5. 新副本和转码临时文件放在移动硬盘共享根下的隐藏目录 `.lpmove-keep`，由接收助手写入。播放器的媒体根目录保持只读。系统卡保留队列和数据库。开启自动转码后会逐部迁移 2011 的已完成副本，回读校验并保存新记录后才删除旧副本。硬盘不可写时停止生成，不回退到系统卡。默认副本上限 48 GB，媒体盘预留 12 GB，可在「画质和存储空间」调整。两小时约 3.6 GB。更改设置只影响后续任务，单独清理的影片可手动重新生成。自动转码开启后，完整扫描会回收已移除原片的副本。
6. 副本就绪后重新打开影片。Windows 和安卓在局域网默认原画，远程优先流畅版。播放器上方点当前画质，切换「自动」「原画」或流畅版，沿用原片的观看进度。没有副本时直接打开原画。网页播放器仍按原来的方式播放。

## 客户端删除和恢复

1. 树莓派开启可写文件共享后，在管理中心「设备 → 视频删除权限」给信任的 Windows 或安卓设备点「允许删除」。已有配对可以沿用。播放权限、搬移权限均不会自动授予删除权限。
2. 客户端刷新媒体库，点视频旁的删除图标并确认。局域网和远程均可使用。只能移走已收录、位于允许写入范围内的单个视频，不能删除目录。字幕等其他文件保留。只读目录、链接或文件已改变时操作可能被拒绝。
3. 原片移入同一块硬盘的回收站后从媒体库消失，仍占空间。7 天内可在「媒体库 → 回收站」点「恢复」。要保持原目录存在、共享范围和硬盘一致，重名文件不会被覆盖。已清掉的流畅版可重新生成。
4. 到期后自动永久清理。服务启动时和每 15 分钟检查一次，硬盘离线或不可写时延后处理。请勿手动删除或移动 `.lpmove-keep`。更换共享范围前先恢复要保留的文件，并清理不再使用的副本。

## Windows 看片和搬移

打开 `releases/Windows/LitePlay.exe` 即可。首次升级前，等旧应用传输完成，在托盘右键退出旧版。顶部的「媒体库」用于播放和续播，「视频搬移」沿用当前 Windows 用户的搬移绑定和任务记录。

首次连接 Windows 0.9.3 及以上版本和树莓派 2010 及以上版本时，在家和异地都用同一套步骤。

1. 在[管理中心](https://pi-server.local:8443/)确认「远程播放」中转在线，在「视频搬移」检查接收范围并开启接收。
2. Windows 点「显示配对码」。在管理中心「视频搬移」输入这一个八位码，点「允许播放和传文件」。已有电脑时先点「添加电脑」。
3. 核对两端的家庭指纹，匹配后在电脑点「确认连接，开始使用」。以后用同一 Windows 用户打开即可，播放优先走局域网。

已有播放和搬移授权会保留。只配过其中一项的旧电脑需单独补齐另一项。需要撤销时，在「设备」撤销播放，在「视频搬移」撤销写入。详见[操作指南](docs/MOVE_OPERATIONS.md)。

只想在家看片时，可选「仅在局域网看片」，在可信家庭网络输入局域网 IPv4 和「设备 → 添加设备」生成的六位码。此方式使用 HTTP 配对，不授予写入权限。也可以连接此电脑上的本机服务 `127.0.0.1:8080`。

## M20 Windows 视频搬移测试版

关闭窗口后传输和配对仍在托盘运行，右键托盘图标退出。树莓派 2004 及以上支持原有搬移。

[操作与回退指南](docs/MOVE_OPERATIONS.md)介绍树莓派签名升级、使用「视频搬移」输入电脑配对码和 Windows x64 便携版的使用方式。接收默认关闭。首次请在隔离环境用临时副本测试“仅复制”。“搬移”会在整批验证后尝试直接删除 Windows 原件，实机验收尚未完成。

测试机中转使用 TCP 18083，只有还在使用已下线旧中转的家庭端才需按[中转切换步骤](docs/MOVE_MIGRATION.md)重新绑定。Windows 引擎保留在源电脑上，云端只需要独立中转进程。

## M16 远程播放与统一管理中心

使用[当前版树莓派升级包和客户端](docs/DEPLOYMENT.md#发行文件)即可使用远程预缓冲、分段续传和播放统计。HTTPS 8443 的 `/` 和 `/admin/` 统一进入管理中心。电脑使用侧栏，手机使用底部导航。远程播放默认关闭，启用需有权使用的独立中转进程和私密绑定文件，公网端口随绑定下发，家庭加密直连保留 TCP 7099。详见[测速与远程播放](docs/RELAY.md)。

## 树莓派常驻版 M13 起

把发行版 `install-liteplay.sh` 放进树莓派主目录，使用原来的普通用户执行一次 `bash ~/install-liteplay.sh`。输入 `INSTALL` 后安装并启用开机服务。保存首次密码和证书指纹，打开安装器显示的 HTTPS 地址。媒体盘、扫描范围、Samba、配对和签名更新都在网页管理。详见[树莓派部署](docs/RASPBERRY_PI.md)。后面的终端管理码流程适用于手动启动版。

## 手动运行版网页管理中心

启动新版服务后，在服务器本机访问 `http://127.0.0.1:8080/admin/`。已显式开启 `-lan` 时，同一可信家庭网络内可在手机或电脑浏览器访问 `http://服务器私网IPv4:8080/admin/`。原有的 `/` 仍是播放器，配对页和播放设置中也有管理入口。无需额外安装 Web 服务。

1. 前台运行时在服务终端输入 `admin`。Linux 使用 `-lan` 和 `-control` 时，由同一用户另开终端运行 `./liteplay ctl admin`。在管理页输入八位管理码。管理码单次有效，两分钟过期，最多试错五次。登录仅保留一个会话，24 小时后、退出、服务重启或另一浏览器成功登录时失效。
2. 概览显示服务地址、运行时间、平台、媒体盘在线状态和整个所在卷的容量。打开或刷新时检查存储，不扫描影片。服务详情可查看卷校验配置和 FFmpeg 工具是否在 PATH 中。
3. 选择“添加设备”，将显示的 IPv4 和六位配对码输入播放端。新码覆盖之前的设备配对码，也可以立即作废。只有启用局域网访问后才能生成设备配对码。授权列表支持搜索、重命名和确认撤销。最近访问只统计当前进程内的授权请求。
4. “主机状态”和“实时播放”每 3 秒刷新，提供 CPU、内存、树莓派温度、负载、欠压标记、活跃设备估计和视频发送速率。Windows 提供 CPU 与内存，macOS 暂无主机读数。“硬盘健康”按需检查 Linux 媒体盘 SMART，需要卷校验、工具和硬件支持，详见[部署说明](docs/RASPBERRY_PI.md)。
5. 通过「媒体库 → 管理目录」跨层级勾选任意多个文件夹，点「保存并扫描」。播放器首页只显示所选入口，重启保留。移除只取消共享，保留影片、配对与进度。点击「重新扫描」可按目录和格式重新统计数量与总大小。

新库推荐用 `-media /mnt/liteplay-media -shared-only` 指定允许管理员浏览的共同上级目录，选好目录前播放器看到空库。省略 `-shared-only` 时，新库默认共享整个媒体根。修改启动参数 `-media` 会更换库身份，原配对及进度不会自动迁移。

管理登录与播放器配对独立。HTTP 没有加密，仅用于可信家庭网络，不要将服务端口暴露到公网。不要分享管理码或将命令输出写入日志。

## 树莓派 4B 服务端

**已有 LitePlay 和 Samba 共享**可只更新 M12 的 `liteplay.sh`，用原普通用户执行一次 `bash ~/liteplay.sh setup` 并选 1。之后每次重启只需 `bash ~/liteplay.sh`，按需输入 sudo 密码。启动器仅恢复原盘和原家庭网段的共享，不包含格式化工具。详见[单文件部署](docs/RASPBERRY_PI.md)。

**单文件启动**　将内置服务端的发行版 `liteplay.sh` 放到 64 位树莓派的用户主目录。确认已连接可信家庭网络、系统能打开移动硬盘，普通用户执行 `bash ~/liteplay.sh`。默认扫描整块已挂载的媒体分区，首次有多个分区时按编号选择。选择保存在 `~/.config/liteplay/config.json`，无需为硬盘重新打包。停止后执行 `bash ~/liteplay.sh disk` 可换盘。停止用 `bash ~/liteplay.sh stop`。详见[一键启动](docs/RASPBERRY_PI.md)。

使用 64 位 Linux。先按 [树莓派试播与部署指南](docs/RASPBERRY_PI.md) 在独立临时目录验证，再连接媒体盘。可用 `-volume-uuid` 校验 Linux 原生块设备挂载，后台配对使用同用户的 `liteplay ctl pair`。提供 [可选的 systemd 示例](deploy/linux/liteplay.service)，默认仅回环。ARM64 已交叉构建，真实硬盘及供电待测。

## Intel MacBook Air 与 macOS 客户端

2015 年 MacBook Air 已在 macOS 12.x 上用上一阶段的家庭测试包完成手机样本播放、拖动和断点续播。本轮服务端和独立长测程序已在 Windows 交叉构建，桌面客户端需要在有 Xcode 的 Mac 上构建。原生客户端和长期运行的实机验证进度见 [STATUS](STATUS.md)。

- 本轮测试包位于开发机 `%LOCALAPPDATA%\LitePlay\LitePlay-M5-Intel-Mac.zip`。在家中使用 [Mac 部署与验收指南](docs/MACOS.md)。服务端和长测程序均无需在目标机安装 Go。可直接使用自带网页或已配对的手机访问。
- 服务启动时可以暂不接入外置媒体盘。重新连接到原挂载路径后，新请求可重新读取。原生客户端的目录页收到 503 时每 5 秒尝试刷新。macOS 可选 `-volume-uuid`，用于核对外接卷身份。
- [用户级 launchd 示例](deploy/macos/dev.liteplay.server.plist) 默认仅回环监听，需手动编辑和加载。没有自动安装服务或修改开机项。启用局域网前请先在前台完成配对。
- 在具备 Flutter、Xcode 和 CocoaPods 的 Mac 上执行 `bash client/build-macos.sh`。桌面客户端默认访问本机，播放设置中可以转到其他家庭服务器。曾经配对的地址和凭据从钥匙串恢复。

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

## iPad Safari 播放

1. 先在电脑上启动服务，打开 [本机网页](http://127.0.0.1:8080/) 检查目录。网页随服务端一起构建，使用时无需安装 Node.js，也不依赖外部网站。本机访问免配对。
2. 在可信家庭网络上，按下方局域网命令使用电脑的私网 IPv4 地址重新启动服务。iPad 连接同一 Wi-Fi，在 Safari 地址栏输入服务终端显示的完整网址，例如 `http://192.168.1.8:8080/`。把示例 IP 换成电脑的地址。
3. 在服务终端输入 `pair`，在网页填写设备名称和六位配对码。浏览器保存本机凭据，配对码不能重复使用。关闭无痕窗口或清除网站数据后可能需要重新配对。设置中的“忘记此服务器”只清除此浏览器的凭据。服务端输入 `devices` 和 `revoke 编号` 可撤销授权。
4. 打开文件夹或“继续观看”，点视频播放。Safari 要求手动启动时，再点一下画面内的播放按钮。可调倍速、切换同目录的上一集和下一集，在设置中开关续播回退及自动连播。建议先点网页内的“返回”再关标签页，强制退出可能丢失最后几秒。
5. 各端使用同一原片 ID 和毫秒进度。每 5 秒及暂停、返回、切到后台时尝试保存。发现其他设备写入新版本时会提示并停止覆盖。重新打开视频可接续最新进度。

### 网页播放能力

| 片源 | 网页处理方式 |
| --- | --- |
| 兼容 MP4 / M4V / MOV | 使用 HTML video 和 HTTP Range 直接播放。具体编码支持取决于设备 |
| H.264 或 HEVC 的 MKV、需要转换音频的 MP4 | 需要浏览器原生 HLS 支持。按关键帧生成点播列表，按请求复制视频流并封装为 fMP4。AAC 直接复制，其他可解码音轨转双声道 AAC，可选音轨或关闭声音 |
| SRT、ASS、SSA、WebVTT、MOV 文本字幕 | 选择内嵌字幕后按需转为 WebVTT。复杂字体、特效和定位可能丢失 |
| PGS 图形字幕、VC-1、设备无法解码的 HEVC 或异常索引 | 请改用 Windows 或 Android 原生客户端。HLS 不会把不兼容的视频转为 H.264 |

服务端需在 PATH 中找到支持 `fd` 协议的 `ffmpeg` 与 `ffprobe`。本机使用 FFmpeg 9.0.1。缺少工具时仅尝试直接播放 MP4 等兼容容器，原生客户端取流不受影响。可从 [FFmpeg 下载页](https://ffmpeg.org/download.html) 获取适合系统的版本，安装后重启服务并执行以下检查。

```powershell
ffmpeg -version
ffprobe -version
ffmpeg -hide_banner -protocols | Select-String '  fd$'
ffprobe -hide_banner -protocols | Select-String '  fd$'
```

兼容播放不在媒体目录写文件。每次只生成一个分片，单次分片输出上限 96 MiB，WebVTT 上限 4 MiB。最近一个分片只驻留内存，空闲 90 秒回收。分片时间索引存入独立 SQLite 库，重开同一影片时可复用。探测超时 12 秒，兼容请求超时 25 秒。超高码率、关键帧间隔过长、超长影片和大文件字幕扫描可能触及限制。首次打开大文件还需等待机械盘读取关键帧索引。Windows 的浏览器测试不能代表 iPad 实机表现。

## 局域网启动与 Android 手机和电视配对

**仅在自己管理的可信家庭网络启用。** 当前使用明文 HTTP，同一网络中的其他人可能看到媒体、配对码和设备凭据。不要连接公共 Wi-Fi，不要转发端口。应用不会调整防火墙或路由器。

1. Windows 上运行 `ipconfig` 找到连接家庭网络的网卡 IPv4 地址。停止原服务，在下面的命令中输入实际地址。只支持 10.x.x.x、172.16.x.x 至 172.31.x.x、192.168.x.x。不要填路由器地址。

```powershell
$ip = Read-Host '请输入电脑的家庭网络 IPv4 地址'
& "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" -media "$HOME\projects\LitePlaySamples" -data "$env:LOCALAPPDATA\LitePlay\data" -lan $ip
```

2. 将 `releases/Android/` 下的 APK 安装到自己的 Android 手机或电视。测试包支持 Android 7.0 及以上的 ARM32 和 ARM64 设备，使用本机调试签名，不用于应用商店分发。
3. 在**运行服务的终端**输入 `pair` 并回车。在 Android 客户端填写电脑 IPv4 地址、设备名称和六位码。每台设备单独生成新码，120 秒后过期，连续试错 5 次需重新生成。配对码请勿截图或分享。不要把终端输出重定向到日志。
4. 终端输入 `devices` 查看编号。输入例如 `revoke 2` 撤销编号 2。客户端可能还能播放已缓冲的内容。设备端选择“播放设置 → 忘记此服务器并重新配对”只清除本机凭据。服务端撤销记录在重启后仍有效。
5. 已经配对的设备可直接用同一签名的新版 APK 覆盖安装，保留原有应用数据。不要先卸载或清除数据。服务端地址及配对记录保持不变时无需重新配对。

### 电视遥控器与手机播放器（Android 0.6.0）

Android 播放视频时保持亮屏，普通播放和全屏都生效。暂停、播完、切到后台或退出播放后，屏幕重新按系统设定的时间休眠，无需更改手机设置。

| 操作位置 | 用法 |
| --- | --- |
| 电视媒体库 | 看薄荷绿色选中框。上下选择，确认或右键打开目录项，左键或返回键退回上层。长列表会自动滚动。 |
| 电视继续观看 | 左右切换影片，确认播放，下键进入文件列表。 |
| 电视顶部工具栏 | 从第一行向上进入，左右切换刷新和播放设置，确认执行。连接失败时可选“重新连接”。 |
| 电视播放页 | 确认暂停或继续，左右跳转 10 秒，上键选音轨，下键选字幕，返回键先关菜单，再退出播放。 |
| 手机播放页 | 单击显示或隐藏控件，双击暂停或继续。点右下角全屏进入横屏，返回键先退出全屏。 |
| 手机上下滑动 | 左半屏调当前窗口亮度，右半屏直接调手机系统媒体音量。向上增大，向下减小。退出播放后恢复原有亮度，保留媒体音量。 |
| 手机左右滑动 | 向右快进，向左快退。滑动时预览时间，松手后跳转。大跨度定位可用下方进度条。 |

手机的音轨和字幕按钮位于右上角。播放时控件约 3 秒后自动隐藏。每次右侧纵滑都从当前系统媒体音量起调，百分比按系统实际档位显示。调整会影响同一输出设备上的其他媒体应用。不同机型的遥控按键、横屏和解码能力见 [实机验收步骤](docs/TESTING.md)。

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

另开终端检查服务。根地址提供播放网页。目录结果含个人文件名，请勿公开。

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

在 `server` 下运行。使用 Go 1.26.12。交叉构建使用独立子进程，避免影响当前终端后续的 Go 命令。

```powershell
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\LitePlay\bin" | Out-Null
go build -trimpath -o "$env:LOCALAPPDATA\LitePlay\bin\liteplay.exe" .
pwsh -NoProfile -Command '$env:GOOS="darwin"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"; go build -trimpath -o "$env:LOCALAPPDATA\LitePlay\bin\liteplay-darwin-amd64" .'
pwsh -NoProfile -Command '$env:GOOS="darwin"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"; go test -c -trimpath -o "$env:LOCALAPPDATA\LitePlay\bin\liteplay-soak-darwin-amd64" .'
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

[播放验收脚本](client/verify.ps1) 需要旧版开发环境中独立的 Windows 测试运行器、本机 `%LOCALAPPDATA%\LitePlay\bin\liteplay.exe` 服务端、FFmpeg、ffprobe 和空闲的 8080 端口。它在临时目录生成 30 秒无声 MKV，默认使用 H.264 640×360，`-Hevc` 使用 HEVC 1920×1080。脚本用单独的测试入口运行 Windows 原生播放页，检查内存解码帧、定时保存、跳转暂停、续播、冲突和源文件哈希。不会打开用户媒体目录。`-SkipBuild` 复用刚构建的验收入口。

其他 Windows 开发机可按 [Flutter 官方安装说明](https://docs.flutter.dev/install/manual) 配置 SDK，在具备 Visual Studio 和插件符号链接权限时，在 client 目录运行 `flutter pub get`、`flutter build windows --release`。这条标准构建路径尚未在本机验证。

## 后续开发

项目约定见 [AGENTS.md](AGENTS.md)，首次任务见 [FIRST_TASK.md](FIRST_TASK.md)，本轮记录见 [STATUS.md](STATUS.md)。继续开发时可使用以下指令。

> 先读 STATUS.md 的最新记录、当前任务、AGENTS.md 和 [AI 交接指南](docs/AI_HANDOFF.md)。按本次用户要求选择改动范围，实际运行测试并更新交接记录。缺少实机时注明待测项。

实机阶段可在项目外的独立目录准备 MKV 和 Remux 测试片段，无需上传。macOS 部署和电视实测见[路线图](docs/ROADMAP.md)。
