# LitePlay 部署与升级指南

适用于树莓派 4B 常驻版 2012、Windows 0.10.1 和 Android 0.9.1。后续版本请结合 [STATUS.md](../STATUS.md) 最后一节核对。开发接手见 [AI 交接指南](AI_HANDOFF.md)。

## 我应该从哪里开始

| 现在的情况 | 要做的事 |
| --- | --- |
| 已经能打开树莓派管理中心，只想升级 | 走[已有设备升级](#已有设备升级)，保留原配对和可用的中转绑定 |
| 刚装好树莓派系统，或还在手动运行 `liteplay.sh` | 走[首次安装](#首次安装)，只需执行一次安装脚本 |
| 只想在家看片 | [挂载硬盘](#挂载硬盘与文件共享)后[配对播放器](#连接客户端)，可以跳过共享、中转和转码 |
| 需要远程播放、Windows 搬移 | 先[检查中转](#远程播放)，再[连接客户端](#连接客户端) |
| 想省带宽或在客户端删片 | 配好可写共享，再看[转码与回收站](#转码与回收站) |
| 第一次在 Windows 上开发 | 按[全新开发环境](#全新开发环境)拉取源码、安装工具、运行本地测试 |
| 只有 GitHub 源码，没有安装包 | 从[构建机准备](#构建机准备)开始。私有材料需单独交接 |

**已有设备先看版本号。** 管理中心显示 2012 且两个客户端已更新，就不需要再安装这批包。升级树莓派不会更新云端进程。普通升级不要换绑，也不用重新配置 Samba。

## 发行文件

发行包由构建机产生，在项目根目录 `releases/` 下，Git 仓库不包含这些二进制文件。通过可信渠道取得所需文件。不要把整个工作目录、密钥或数据库发给接手方。

| 相对 `releases/` 的路径 | 使用位置 |
| --- | --- |
| `RaspberryPi/install-liteplay.sh` | 树莓派普通用户执行一次。已包含同版程序 |
| `RaspberryPi/LitePlay-2012.lpu` | 已安装的树莓派在管理网页上传。无需逐版打补丁 |
| `Windows/LitePlay.exe` | Windows x64 播放和搬移合并版 |
| `Android/LitePlay-0.9.1-android.apk` | Android ARM64 或 ARMv7，保留数据覆盖安装 |
| `Relay/LitePlay-Relay-linux-x64.tar.gz` | 仅部署或维护独立中转时用，不含凭据 |
| `SHA256SUMS` | 校验同批发布文件。另存旧包时一起留存 |

在 Windows 项目根目录用 PowerShell 校验完整的本地发行目录。只拿到单个包时，用 `Get-FileHash -Algorithm SHA256 -LiteralPath 文件路径` 与发布方提供的对应哈希比对。

```powershell
$ErrorActionPreference = 'Stop'
Get-Content -LiteralPath releases/SHA256SUMS | ForEach-Object {
    $hash, $name = $_ -split '  ', 2
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path releases $name)).Hash
    if ($actual -ne $hash) { throw "校验失败 $name" }
    "通过 $name"
}
```

## 已有设备升级

1. 记下当前构建号、共享范围、远程连接状态和上个可用版本。等待 Windows 搬移及原件清理结束，暂停播放与共享写入。备好独立的原片备份及一致的应用数据备份。首次从早期 2001 版跨版本升级时，先读[搬移注意事项](MOVE_OPERATIONS.md)，旧搬移授权可能需要重新签发。
2. 在家庭网络打开 [管理中心](https://pi-server.local:8443/)。实际主机名不同时用安装器显示的地址。`/admin/` 和 `/` 进入同一管理中心。
3. 进入「设置 → 系统设置 → 版本更新」，选择 `LitePlay-2012.lpu`，点「验证并更新」。当前构建号必须更低，包与原安装使用同一签名密钥，大小不超过 48 MiB。更新短暂中断服务，完成后重新登录。
4. 确认版本、播放服务、媒体盘、共享和原配对正常。已有可写共享但提示助手未就绪时，确认没有传输，再在「设置 → 文件共享」对原范围点「重新应用共享」。这会短暂停播。
5. Windows 先从系统托盘右键退出旧进程，再替换并启动 `LitePlay.exe`，沿用同一 Windows 用户。安卓直接覆盖安装 APK。若提示签名冲突，先向原构建者核对签名，不要先卸载或清空数据。
6. 做[升级验收](#升级验收)。本次 2012 更新可以沿用原有可用中转。

**为什么不用重装？** 常驻版把稳定启动器、版本程序和用户数据分开保存。网页上传后，启动器验证签名、架构和构建号，暂存候选版本并试启动。管理页及已启用的播放器就绪后才记为当前版本。候选版在确认前退出，下次启动会使用原版本。安装器负责的启动器、系统服务和证书不会随一般网页更新重装。参见 [boot.py](../deploy/linux/host/boot.py) 和 [agent.py](../deploy/linux/host/agent.py)。

## 首次安装

准备 64 位 Raspberry Pi OS、systemd、普通 sudo 用户、Python 3.10+、OpenSSL 3、iproute2 和 util-linux。先接入可信家庭网络。旧版用户沿用原部署账户。下方的 `piuser` 与 `pi-server.local` 是示例，按实际替换。

在 Windows 项目根目录复制安装器，或用其他可信方式把同一文件放进树莓派用户主目录。

```powershell
scp ./releases/RaspberryPi/install-liteplay.sh piuser@pi-server.local:~/
ssh piuser@pi-server.local
```

在树莓派终端确认 `uname -m` 输出 `aarch64`，执行一次

```bash
bash ~/install-liteplay.sh
```

- 按提示输入 sudo 密码，了解安装影响后输入 `INSTALL`。安装器会安装并启用 `liteplay-host.service`，缺少 Samba 时会通过 apt 安装，可能同时启动 SMB 服务。安装完成后不要再并行启动旧脚本。
- 私下保存终端显示的首次密码、管理地址和证书 SHA-256 指纹。第一次打开网页时先核对指纹，再登录并设置至少 12 位的独立管理密码。指纹不符应停止登录并查明原因。
- 现在可以在网页配置硬盘和客户端。常驻版开机恢复登记的分区，日常无需 SSH。换网段、丢失管理密码、系统故障等仍可能需要在树莓派本机维护。

## 挂载硬盘与文件共享

1. 进入「设置 → 媒体硬盘」，点「刷新」。按卷标和容量核对 USB 分区，点「挂载并记住」。不需要把设备名或 UUID 写进源码。系统可以识别硬盘但仍未挂载，`sda` 是整盘，`sda1` 通常是分区。
2. 支持 EXT4 和 NTFS。未列出分区时先查是否被桌面或其他挂载配置占用，或存在重复 UUID。先结束读写并安全卸载其他挂载，切勿格式化已有数据的盘。NTFS 提示 dirty 时不要强制写入，先备份并修复文件系统。
3. 「媒体库 → 媒体库来源」选「整个媒体分区」或「自选文件夹」，点「应用范围」。自选模式再用「管理目录」添加文件夹。整盘模式启动时扫描，新增影片可手动刷新或扫描。
4. 若需要搬移、转码或回收站，在「设置 → 文件共享」保存至少 12 位的独立密码。优先选「仅 Media 文件夹」。只有整块盘都允许通过 SMB 读写和删除时才选「整个媒体分区」，然后点「应用共享」。Windows 资源管理器访问 `\\树莓派局域网IP\Media`，用户名 `liteplay-smb`。
5. 「媒体硬盘」显示「已挂载 · 只读」是播放入口的状态。接收助手另走受限可写入口。扫描整盘不代表共享整盘。若视频位于盘根下的 `movies`、`series`，只共享 `Media` 时这些目录仍可能能播放，但不在该共享的可写范围内。

**换盘或缩小范围前**，先完结搬移、恢复仍需保留的回收站影片、按需清理旧副本并停播。网页「卸载硬盘」会关闭共享并取消自动挂载。重新插盘后要重新登记并确认共享。不要直接修改 `.lpmove-keep`。

## 远程播放

| 连接 | 端口与用途 |
| --- | --- |
| 家庭浏览器 → 树莓派 | HTTPS 8443 管理。HTTP 8080 用于局域网播放和首次配对 |
| 支持加密直连的客户端 → 树莓派 | 家庭 TLS 7099 |
| 树莓派、异地客户端 → 公网测试机 | TCP 18083，共用一个中转。18093 预留，无自动切换 |

无需在路由器公开家庭的 8443、8080、7099 或 SMB。测试机上的中转与树莓派常驻服务相互独立，只有后者随安装默认自启。

1. 已有「中转在线」时直接验证客户端。新绑定需要管理员私下提供与当前中转匹配的 `LitePlay.lpr`。在「设置 → 远程播放」选文件，设置每月播放上限，访问方式选「允许远程播放」，点「保存远程设置」和「检查连接」。
2. 管理页只使用 `.lpr`。`broker.json` 留在中转端。`.lpu` 是系统升级包，`.lpmove` 是旧式一次性搬移绑定文件。它们不能互换，也不要把私有绑定上传到 Git。
3. 手机首次在家配对。已配对的手机在家庭 Wi-Fi 下进入媒体库的播放设置，点「同步远程播放」。换绑后重新同步。先验证家庭直连，再切换到移动网络，重新打开影片验证远程播放。
4. 如遇卡顿，先停播再点「开始测速」。该结果只测家庭端经中转返回家庭端的链路，不覆盖手机。对比同一片源的原画和流畅版、客户端缓冲秒数、拖动前后的请求与替换次数。检查家庭上行、树莓派 Wi-Fi、云端出网、外部网络和 VPN。详见[带宽排查](RELAY.md#远程卡顿排查)。

## 连接客户端

**安卓或仅局域网观看的 Windows**　在管理中心「设备 → 添加设备」生成六位码。客户端输入树莓派局域网 IPv4 和配对码。Windows 可选「仅在局域网看片」。该方式不授予搬移权限。明文 HTTP 首次配对只在可信家庭网络进行。

**Windows 看片和搬移**　准备好可写共享及在线中转。电脑可在异地，批准操作需能访问家庭管理页。

1. 管理中心「视频搬移」核对接收范围，点「开启接收」。Windows 打开 `LitePlay.exe`，点「显示配对码」。
2. 在「视频搬移」输入电脑上的八位码，点「允许播放和传文件」。已有电脑先点「添加电脑」。核对两端的家庭指纹，一致后在电脑点「确认连接，开始使用」。
3. 配好后同一 Windows 用户重启应用无需再输码。已有单项授权的旧电脑只补缺少的一项。停用电脑时分别在「设备」和「视频搬移」撤销播放与写入。
4. 第一批只用可丢弃的小样片。选目标目录和「仅复制」，添加文件，点「检查文件」，核对清单后复制。检查阶段会读取完整源文件计算校验值。完成后核对目标内容、播放情况和 Windows 源文件。
5. **「搬移」验证成功后可能直接删除 Windows 原件，不经过下面的 7 天回收站。** 有独立备份并验证「仅复制」成功后再使用。关闭窗口可能只是隐藏到托盘。断传、继续和清理异常见[搬移指南](MOVE_OPERATIONS.md)。

## 转码与回收站

- **转码**　在「设置 → 视频转码」确认媒体盘可写，若缺少工具，按页面提示确认安装 FFmpeg。点「开启自动转码」。默认最高 1080p、总码率 4 Mbps、30 帧/秒，配额 48 GB、预留 12 GB，可调整。两小时约 3.6 GB。低码率、HDR 等影片可能跳过。播放与搬移会让队列暂缓。
- **存储**　新副本和转码临时文件放在共享根下的 `.lpmove-keep`。2011 已完成的副本在自动转码开启后逐个迁移，回读校验、保存新记录后再释放旧空间。不可写时不会向系统卡生成新副本。重新打开影片后，自动模式在家优先原画，远程优先就绪的流畅版。
- **删除**　在「设备 → 视频删除权限」仅对信任的设备点「允许删除」。客户端刷新媒体库，点视频旁的删除按钮并确认。原片移入同一块盘的回收站，所有设备的媒体库都会失去该片，空间仍被占用。7 天内可在「媒体库 → 回收站」恢复，不能覆盖同名文件。
- **到期**　服务启动和每 15 分钟检查一次。到期且身份核对成功才永久清理，硬盘离线、不可写或身份不一致时暂缓。此机制只覆盖客户端的删除操作。通过 Windows 资源管理器或 Samba 直接删除不享受此保护。

## 升级验收

仅测试已启用的功能。用可丢弃的样片，不用唯一原件测试删除。

- [ ] 重新登录后版本正确，原媒体库、配对与观看进度仍在，原盘正常挂载。
- [ ] 局域网起播、拖动和续播正常。外网重新打开同一视频，核对连接类型、画质与缓冲。
- [ ] Windows 仅复制成功，目标目录和内容正确，原件还在。退出托盘并重开，无需重新配对。
- [ ] 高码率 SDR 测试片完成转码，媒体盘空间和副本计数有变化。客户端能切回原画。
- [ ] 未授权设备看不到删除按钮。授权设备删除测试片后，管理中心能恢复，重名时原文件不被覆盖。不要修改系统时钟来模拟到期。
- [ ] 下次正常重启后，管理页、已登记的硬盘与共享可用。单独确认公网中转在线。

## 故障与回退

| 现象 | 优先处理 |
| --- | --- |
| 网页打不开 | 核对家庭网段和主机 IP。在树莓派本机查看 `sudo systemctl status liteplay-host --no-pager`，用 `lsblk -f` 确认分区及挂载。不要公开原始日志 |
| 提示签名或版本不符 | 查签名来源和当前构建号，不改包名绕过校验，不覆盖原密钥 |
| 转码等待硬盘、无法删除 | 检查可写共享、原目录权限、卷、搬入范围及设备授权，按原范围重新应用共享。不要扩大共享或强制挂载来排障 |
| 任务失败、清理结果不明 | 暂停相关操作，保留源文件和任务状态，先检查「清理详情」，不要手动删除隐藏目录 |
| 更新后异常 | 仍能登录时选「设置 → 系统设置 → 版本更新 → 回退」，前提是有上一版本。重新登录核对构建号和播放 |

回退只切换程序，不恢复文件、数据库、系统配置或已清理的 Windows 原件。旧程序可能无法管理新回收站，回退前尽可能先恢复需要的影片。保护 `~/.local/share/liteplay`、`/var/lib/liteplay-host`、媒体盘和独立签名材料，处理数据库备份时确保一致性。**回收站不能代替备份。**

## 中转维护

当前项目约定使用获准的 Ubuntu x64 测试机，目录 `/opt/liteplay-relay-2002`，目录后缀是历史名称。不要在生产机恢复旧进程。以下为维护说明，未对服务器执行操作。

### 已有实例

管理员在测试机上只读检查。若不是 root，请使用获授权的 sudo 权限。

```bash
cd /opt/liteplay-relay-2002 || exit 1
sha256sum -c SHA256SUMS
sudo python3 -I -B start-relay.py status
ss -Hltpn 'sport = :18083'
```

若确认是重启后进程未运行、端口空闲且校验通过，获准后在同一目录运行 `sudo python3 -I -B start-relay.py`，再查状态与家庭端「中转在线」。校验失败或端口被占用先停止操作，不结束其他业务进程。停止或替换实例会中断两类传输，详见[维护与回退](MOVE_MIGRATION.md#测试机维护)。

### 全新独立实例

只在确有新部署需求且已获授权时进行。已有可用实例跳过本节。不要把新包直接解压到活动目录。

1. 在受控、空的临时目录以普通用户解压受信任的 `LitePlay-Relay-linux-x64.tar.gz`，核对包内只有 `liteplay-relay`、`start-relay.py` 和 `SHA256SUMS`，执行 `sha256sum -c SHA256SUMS`。
2. 在该目录设置 `umask 077`。只有新建一套身份时，运行 `./liteplay-relay init 公网IPv4 -port 18083`，把占位符换成实际地址。将 `LitePlay.lpr` 私下交给家庭端管理员，在受限位置备份。已有身份迁移应沿用配套凭据，不能覆盖重建。
3. 用管理员权限在**尚不存在**的 `/opt/liteplay-relay-2002` 安装已核验的程序、启动脚本、校验清单和 `broker.json`。目录及文件由 root 所有，目录和二进制权限 0755，脚本及清单 0644，凭据 0600。不要把 `.lpr` 放进运行目录。
4. 确认 TCP 18083 已获准且空闲，专用数字 UID/GID 53471 未被使用。启动脚本按固定目录选择端口，不能随意改名。按上一节校验、启动、核验进程和监听，再完成家庭端绑定与跨网验收。无需 Docker 或新的系统服务。网络访问策略由服务器管理员处理。
5. 公网地址或端口变动时同步更新 Windows 构建用的地址文件并重建客户端。切换身份后重新绑定家庭端、同步手机、核对 Windows 授权。仅替换中转程序且沿用原地址与凭据时不需要重新生成绑定。

## 全新开发环境

以下步骤从一台 Windows x64 电脑开始，命令使用 PowerShell 7。**开发和测试不需要树莓派、真实媒体盘、线上中转或发布私钥。** 只做后端时完成第 1、2 步即可。只做客户端时完成第 1、3 步。正式发版再看[构建机准备](#构建机准备)。

### 1. 选择工具并拉取源码

先安装 Git 和 PowerShell 7.3+，再按任务安装下表中的工具。版本是项目验证过的组合。安装在其他位置时按实际路径设置环境变量。首次联网需能访问 GitHub、对应的依赖仓库及 SDK 下载源。

| 开发目标 | 所需工具 | 可以稍后再装 |
| --- | --- | --- |
| 服务端和接口 | Go 1.26.12，版本见 [go.mod](../server/go.mod) | 纯 Go SQLite 驱动无需单独启动数据库。转码集成测试才需要支持 fd 输入的 FFmpeg 和 ffprobe |
| 管理网页 | Go、Node.js。页面资源随 Go 程序嵌入 | 运行浏览器测试时再准备 Chrome 和可由 Node 加载的 Playwright |
| Flutter 客户端 | Flutter 3.50.4，内含 Dart 3.14.4 | 跑组件测试无需 Android SDK 或 Windows 原生打包工具 |
| 打包和部署脚本 | Python 3.10+，项目验证过 3.15.2 | 各端附加工具见[构建机准备](#构建机准备) |

在计划存放源码的父目录中执行一次。以下命令均不需要管理员权限。

```powershell
git clone --branch main https://github.com/limxinhuang/LitePlay.git
Set-Location LitePlay
git status --short --branch
git log -1 --oneline
```

接下来所有示例都从仓库根目录开始。先读 [STATUS.md](../STATUS.md) 末尾、[项目约定](../AGENTS.md) 和 [AI 开发交接](AI_HANDOFF.md)。检查项目中是否已有未提交改动，再开始编辑。

### 2. 运行 Go 服务端测试

确认 `go` 在 PATH 中。若按本项目工具布局解压，可先执行 `$env:Path = "$HOME\tools\go1.26.12\go\bin;$env:Path"`。新环境保留可用的 Go 模块下载源，空缓存时不要设置 `GOPROXY=off`。

```powershell
go version
$env:CGO_ENABLED = '0'
go -C server mod download
go -C server test -count=1 -run '^Test(CatalogScope|FoldersAndStream|LocalBoundary)$' -v .
```

预期三个测试通过，覆盖目录范围、视频读取和本机访问边界。测试使用临时数据。`-C server` 指定 Go 模块所在目录，省略它会在仓库根目录找不到 `go.mod`。

可选的本机试运行会创建独立的空媒体目录和数据库目录。确认本机 8080 端口空闲后再运行。已有其他服务使用该端口时，跳过此步骤。

```powershell
$demo = Join-Path $env:TEMP ("liteplay-demo-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path "$demo\media" -Force | Out-Null
go -C server run . -media "$demo\media" -data "$demo\data"
```

另开终端运行 `Invoke-RestMethod http://127.0.0.1:8080/health`，或在本机浏览器打开 `http://127.0.0.1:8080/`。空目录没有影片是正常结果。按 Ctrl+C 结束。此模式只监听回环地址，树莓派的 8443 常驻管理中心需单独部署。

### 3. 运行客户端测试

将 Flutter SDK 解压至 `$HOME\tools\flutter` 或修改下方第一行。先让 Flutter 初始化 SDK，再使用随附的 Dart 还原依赖。以下设置仅对当前终端生效。

```powershell
$env:FLUTTER_ROOT = "$HOME\tools\flutter"
$env:Path = "$env:FLUTTER_ROOT\bin;$env:Path"
flutter --version
dart --version
foreach ($app in 'client', 'move_ui', 'desktop') {
    Push-Location $app
    try {
        dart pub get --enforce-lockfile
        if ($LASTEXITCODE) { throw "依赖还原失败 $app" }
    } finally { Pop-Location }
}
```

`desktop` 引用 `client` 和 `move_ui` 两个本地包。首次还原需要联网。Windows 打包脚本后续会使用离线缓存，若报包缺失，先在同一用户和同一 SDK 下重新执行上面的还原命令。不要删除锁文件或直接升级所有依赖。

```powershell
Push-Location client
flutter test --no-pub -r expanded
Pop-Location
Push-Location desktop
flutter test --no-pub -r expanded
Pop-Location
git status --short --branch
```

两组测试应分别报告 `All tests passed!`。检查是否意外修改了受跟踪文件。如需静态检查、真实 FFmpeg 测试、管理中心浏览器测试或 Linux 文件权限测试，按[开发验证清单](AI_HANDOFF.md#在新工作区验证)继续。纯本地开发到这里即可。

## 构建机准备

先完成[全新开发环境](#全新开发环境)中对应的工具和依赖准备。从项目根目录运行 `python -B build.py --help` 确认入口。按需构建单个平台即可。发布凭据只由授权维护者在项目外配置，不写入仓库或聊天。

| 目标 | 必需条件或容易遗漏的配置 |
| --- | --- |
| 共同 | Windows 构建机，Python 3.10+，PowerShell 7.3+，Go 1.26.12。Flutter 客户端需要匹配锁文件的 SDK 和依赖缓存 |
| 树莓派 | 用 `python -m pip install cryptography` 安装签名依赖。更新现有设备需同一发布私钥 `%LOCALAPPDATA%\LitePlay\signing\release.key`。缺少原密钥时不能给现有设备签发更新 |
| Windows | 先执行 `flutter precache --windows`。安装 LLVM-MinGW 到 `%USERPROFILE%\tools\llvm-mingw-20261215-ucrt-x86_64`，确保 7-Zip 位于 `%ProgramFiles%\7-Zip\7z.exe`。首次完整构建会下载并校验 mpv 和 ANGLE。`%LOCALAPPDATA%\LitePlay\relay-address.txt` 写一行 `公网IPv4:18083`，用实际 IP。应用会包含此地址，请勿公开分发 |
| Android | 安装 JDK 17 并配置 `JAVA_HOME`。Android SDK 默认放在 `%USERPROFILE%\tools\android-sdk`，准备 Platform 36、Build Tools 36.0.0 和 NDK 28.2.13676358。先用 `flutter doctor -v` 检查配置及许可证。当前 [Gradle 配置](../client/android/app/build.gradle.kts) 在 release 构建使用 debug 签名配置，默认签名库为 `%USERPROFILE%\.android\debug.keystore`。覆盖安装要求签名一致 |
| 中转 | Go 交叉构建 Linux amd64，私有凭据独立保管。归档内不含绑定 |

首次配置 Android 时，若 SDK 安装在脚本默认目录，可在当前终端设置 `$env:ANDROID_HOME = "$HOME\tools\android-sdk"` 后运行 `flutter doctor -v`。验证覆盖安装时，对已安装版本的 APK 和待发 APK 分别执行 `apksigner verify --print-certs 文件路径`，核对签名证书 SHA-256 摘要。请比较证书摘要，两个版本的 APK 文件哈希通常不同。

**没有发布密钥时**，仍可在 Windows 验证树莓派编译及生成未签名负载。安装上表的 Python 依赖后，在仓库根目录另开一个 PowerShell 会话执行以下命令。结束后关闭该终端，避免 Linux 交叉编译变量影响 Windows 本机测试。

```powershell
$env:GOOS = 'linux'
$env:GOARCH = 'arm64'
$env:CGO_ENABLED = '0'
$out = Join-Path $env:TEMP ("liteplay-arm64-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $out | Out-Null
go -C server build -trimpath -o "$out\liteplay-arm64" .
if ($LASTEXITCODE) { throw 'ARM64 编译失败' }
python -B deploy/linux/build-appliance.py "$out\liteplay-arm64" "$out\unsigned" 1 --unsigned
```

此处的 1 只是本地测试编号，`.unsigned.gz` 不能上传管理中心。若要给一套全新、独立的树莓派环境建立自己的签名身份，按[首次签名说明](RASPBERRY_PI.md#维护者打包)使用独立的项目外密钥目录和输出目录。已有设备沿用其信任的发布身份。

### 正式打包

在仓库根目录按需选择一条执行。以下树莓派示例只适用于本地和目标设备最高版本均为 2012，后续请使用更大的新编号。

```powershell
python -B build.py pi --number 2013
python -B build.py windows
python -B build.py android
python -B build.py relay
```

`python -B build.py` 可一次构建四端。树莓派默认编号从本地已有包递增，空发布目录推算的编号可能低于线上版本。先核对已部署构建号，发布前备份需要保留的旧包。构建只更新本机 `releases/`，不推送代码、不安装到设备、也不改变中转。更多验证命令见[开发交接](AI_HANDOFF.md)。
