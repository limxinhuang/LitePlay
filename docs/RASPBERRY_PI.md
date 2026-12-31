# LitePlay 树莓派 4B 试播与部署

> 当前常驻版请先读[部署与升级指南](DEPLOYMENT.md)。下方 M12 及更早的手动流程和磁盘转换均不属于常驻版安装步骤。

## M16 远程播放与统一管理中心

已使用 M13 起的同签名常驻版时，停止播放和文件传输，按[升级步骤](DEPLOYMENT.md#已有设备升级)上传新版 `.lpu`。使用同版安装器全新安装时无需重复上传。云端中转为可选功能，详见[远程测速与排查](RELAY.md)。

管理地址仍是 `https://pi-server.local:8443/`，旧书签 `/admin` 和 `/admin/` 会自动跳回这里。概览显示主机状态、容量和实时播放。手机底栏的「系统」中可切换「系统设置」「媒体硬盘」「文件共享」。未挂盘或播放进程停止时，这些页面仍可用。重启播放服务后如未恢复，点击右上角刷新。

升级包包含完整的 Linux ARM64 服务端、嵌入式网页、设备管理和共享脚本。同一签名系列可跨版本直接更新。原安装器保存的公钥负责验签，启动器检查架构和版本，解包到新版本目录，记录一次试启动。启动成功后才切换当前版本。配对、密码、媒体库、远程绑定和播放进度独立存放。包内不含 Android 客户端、云端进程、系统依赖或启动器。

## M13 起只安装一次

适用于 64 位 Raspberry Pi OS、systemd、Python 3.10+、OpenSSL 3 和支持 MOUNTPOINTS 的 lsblk。先暂停播放和文件传输，使用之前部署 LitePlay 的普通用户。保留原数据库备份。只需要发行版的 `install-liteplay.sh`，源码目录里的 Python 文件无需复制。

在 Windows PowerShell 中可通过以下命令复制。把 `piuser` 换成树莓派的实际用户名。主机名解析失败时换成树莓派的实际 IP。

```powershell
scp "./releases/RaspberryPi/install-liteplay.sh" piuser@pi-server.local:~/
```

在树莓派终端执行一次

```bash
bash ~/install-liteplay.sh
```

1. 正常输入 sudo 密码，阅读提示，输入 `INSTALL`。安装器会接替同用户启动且身份匹配的 M12 播放进程，安装并启用 `liteplay-host.service`。缺少 Samba 时通过 apt 联网安装，软件包可能同时启用 SMB 服务。不会修改路由器、防火墙、sudoers 或 fstab。请勿再同时运行 M12 脚本。
2. 保存首次密码和证书 SHA-256 指纹。打开终端显示的管理网址，例如 `https://pi-server.local:8443/`。浏览器首次会提示自签名证书，先查看证书并核对指纹，一致后才继续。登录后必须设置至少 12 位的新管理密码。会话有效期 24 小时，重启后需要重新登录。播放器仍用局域网 HTTP 8080。
3. 核对媒体硬盘。原卷、挂载点和记录匹配时沿用 M12 的扫描设置和原用户数据。已登记的共享还需核对账户、配置和家庭网段。新装时插入唯一可识别的 USB EXT4 或 NTFS 分区，点击「刷新」和「挂载并记住」。没插盘时也能打开管理页。不要让桌面同时把它挂在其他位置。系统盘、重复 UUID 和有其他挂载的硬盘会被排除。硬盘启动较慢时会重试已登记的分区。
4. 整盘模式每次启动自动扫描。在「媒体库」选择「自选文件夹」并应用后，可以管理目录和扫描。在「设备」配对和撤销授权。切换扫描范围、切换共享或升级会中断播放。新盘的配对和进度单独保存。卸载前停止复制，卸载成功后会关闭共享并取消自动挂载。
5. 新建 Samba 共享时先保存独立密码，再选「仅 Media 文件夹」或「整个媒体分区」。用户名为 `liteplay-smb`，Windows 用 `\\树莓派IP\Media`。该账户有写入和删除权限，整盘包含非视频文件。关闭共享会撤下 LitePlay 托管的共享和可写挂载，不停用其他 Samba 共享。播放器始终使用只读入口。EXT4 写入要求原专用账户和用户组权限，现有不匹配的目录不会被接管。NTFS 有错误时不强制写入。安装器不含格式化入口。
6. 下次发布时在「版本更新」上传同一密钥签发的更高版本 `.lpu`，最大 48 MiB。登录后核对版本号，可手动回退到上一版。新版本在管理页和已启用的播放器就绪前退出，下次启动会回到原版。回退只切换程序，不回滚数据库、系统配置或媒体文件。

管理页仅在安装时选定的家庭 IPv4 网段提供服务。建议收藏主机名地址，IP 变化时优先用主机名。更换整个网段、忘记管理密码、系统无法启动、硬盘报错或证书到期仍可能需要本地维护。管理页面打不开时在本机用 `sudo systemctl status liteplay-host` 检查。需要停用常驻版时用 `sudo systemctl disable --now liteplay-host`，此操作本身不撤下已挂载的盘或共享，请先在网页关闭共享并卸载。保留 `~/.local/share/liteplay` 数据和 `/var/lib/liteplay-host` 配置。

### 维护者打包

用项目要求的 Go 版本与 Python cryptography 在 Windows PowerShell 中运行。构建号必须递增，发行时首次安装只需分发 sh，已有 M13 的设备只需 lpu。默认签名密钥保存在当前电脑的 `%LOCALAPPDATA%\LitePlay\signing\release.key`，需要安全备份，不能随包发送。更换密钥会使旧设备拒绝新包。稳定启动器、证书和 systemd 单元由首次安装器管理，网页更新包含服务端、网页、管理进程和共享逻辑。

```powershell
python build.py pi
```

产物写入 `releases/RaspberryPi/`。该入口只用已有密钥，构建号按本地升级包递增。首次配置见[构建机准备](DEPLOYMENT.md#构建机准备)。

仅在另建一套独立安装时，使用 `python -B deploy/linux/build-appliance.py <ARM64程序> <全新输出目录> <构建号> --keys <项目外专用密钥目录>`。替换全部占位符，密钥目录与分发目录必须分开。首次使用空密钥目录会创建 `release.key`，请妥善保护。后续对该系列发版继续指定同一目录并加 `--existing-key`，使用更高构建号和新的输出目录。默认 `build.py pi` 使用上文的默认密钥位置，不会自动选择自定义目录。

## M12 手动启动版，已安装 M13 可跳过以下步骤

已有整盘共享和播放器时，保留原数据目录和挂载位置，把 M12 发行包里的 `liteplay.sh` 放到树莓派主目录，替换旧启动脚本。旧版其他文件可保留。首次执行一次下面的命令，选 **1** 沿用原共享。

```bash
bash ~/liteplay.sh setup
```

启动器会核对已有播放器与 Samba 的卷记录、共享范围和家庭网段。核对通过后记住选择，在播放器已运行时保留其进程。没有新的格式化或配对步骤。以后重启树莓派，只需执行：

```bash
bash ~/liteplay.sh
```

系统可能要求输入 sudo 密码以恢复挂载。不会写入 sudoers、fstab 或注册开机服务。原共享仅限 Media 时仍然只共享 Media。Samba 由系统提供，服务未运行、网络范围变化、共享配置变化、卷不符或仅剩手动只读挂载时会停止恢复并提示检查。若已有手动只读挂载，请核对硬盘后用 setup 选 3 或 4 明确重新启用对应范围。

首次使用只播放时，直接在挂载硬盘后执行 `bash ~/liteplay.sh`，无需设置 Samba。首次配置写入时请先将兼容分区只读挂到 `/mnt/liteplay-media`，执行 setup 选 3（整盘）或 4（Media 子目录）。须确认写入范围，缺少 Samba 时另行确认安装。EXT4 需符合下方属主要求。发行包不含分区和格式化工具。

| 需要做的事 | 命令 |
| --- | --- |
| 仅检查播放器 | `bash ~/liteplay.sh status` |
| 检查共享挂载 | `bash ~/liteplay.sh samba status` |
| 修改共享密码 | `bash ~/liteplay.sh samba password` |
| 停止播放服务，保留文件共享 | `bash ~/liteplay.sh stop` |
| 停止传输后撤下写挂载，关闭后续联动 | `bash ~/liteplay.sh stop && bash ~/liteplay.sh samba stop` |
| 只关闭后续联动，不改变现有挂载 | `bash ~/liteplay.sh setup` 选 2 |

重新选盘用 `disk`。换盘后需单独设置共享。原有独立脚本仍适用于旧版部署与一次性迁移。

## M11 通用整盘版

升级时把新 `liteplay.sh` 放到树莓派用户主目录，保留原来的挂载位置和数据库。首次替换时暂停播放并执行 `bash ~/liteplay.sh restart`。后续执行 `bash ~/liteplay.sh`。硬盘仍需提前挂载，原来的只读挂载方式可继续使用。

播放器首页直接显示硬盘根目录，根目录视频和原来的 Media 等各层级目录都可访问。服务每次启动在后台扫描一次，跳过链接、常见回收站与系统元数据目录。已配对设备都可浏览该分区的媒体，旧的目录限制在此模式下不生效。新增文件后刷新播放器即可，管理页的数量、大小可用「重新扫描」更新。原来的配对、进度和旧版目录选择不会被清空。

**整盘播放不要求开放整盘写入。** 可以沿用原 Samba 共享。如果想把 Windows 的 `\\树莓派IP\Media` 也改为直接指向整块盘，请先关闭文件传输，执行新版 `bash ~/setup-samba.sh` 并按提示输入 `WHOLE`。这将授权专用账户读写和删除盘上包括非视频在内的文件。已有 Media 文件夹不会移动，重新连接后会在共享根下看到它。LitePlay 仍使用只读挂载。仅共享子目录时请用 `bash ~/setup-samba.sh media`。

## 一键启动（推荐）

用 64 位 Raspberry Pi OS，连上家里的 Wi-Fi 或网线。在文件管理器里确认能打开移动硬盘。把**内置服务端的发行版** `liteplay.sh` 复制到树莓派用户主目录，打开终端，无需 sudo。

```bash
bash ~/liteplay.sh
```

打开终端显示的管理网址，输入八位管理码，点「添加设备」获取配对码。默认整盘扫描，无需选择子目录。服务在后台运行，可以关掉终端。树莓派重启后再执行同一条命令。使用这一方式时可跳过后面的手动解包和服务安装步骤。

| 操作 | 命令 |
| --- | --- |
| 启动或重新获取管理码 | `bash ~/liteplay.sh` |
| 查看网址和状态 | `bash ~/liteplay.sh status` |
| 重启服务 | `bash ~/liteplay.sh restart` |
| 停止服务 | `bash ~/liteplay.sh stop` |
| 停止后重新选盘并启动 | `bash ~/liteplay.sh disk` |

脚本使用系统 Python 3.9+、ip 和支持 MOUNTPOINTS 的 lsblk，启用家庭局域网访问、设备配对、卷 UUID 校验和 `-whole-volume`。仅在可信家庭网络使用。默认选择已挂载的 USB 数据分区，首次有多个可用分区或网卡地址时按编号选择。下次按 UUID 核对原分区，挂载路径变化时优先识别同一卷。分区缺失时不会改选其他硬盘。未识别时检查只读挂载、服务用户读取权限、UUID 和文件系统类型。程序不会挂载、格式化或修改影片，不会配置开机启动。使用自动挂载时留意系统注销可能卸载硬盘。

程序和运行状态保存在 `~/.local/share/liteplay-launcher`，数据库放在 `~/.local/share/liteplay`。从其他方式切换时先停旧服务，备份原数据。首次成功启动生成 `~/.config/liteplay/config.json`，仅保存在当前用户主目录。旧版 `disk.json` 自动迁移，原卷在原挂载点继续使用旧索引、配对和进度。新卷启用 `-volume-library`，同一挂载点换盘时也独立保存配对、进度和索引。换回原盘可复用原库。如果有克隆盘，请勿让多块盘使用相同的文件系统 UUID。

需要限制共享范围时，停止服务，将配置中的 `"scan_mode": "full"` 改为 `"scan_mode": "selected"`，重新启动，在「管理目录」勾选文件夹。切回 full 会让所有已配对设备看到该分区内的全部可播放媒体。启动脚本使用分区挂载点作为媒体根。更换网络地址后可重启服务。

## 已登记的 NTFS 盘一次性转换为 EXT4

**此操作会清空原分区的全部文件。** 需要保留的文件请先备份。只有确定不再需要原盘数据时才使用。日常启动、重启、已有 EXT4 盘都不要运行初始化脚本。

用原来的树莓派用户将新版 `format-disk.sh` 和 `setup-samba.sh` 放在发行版 `liteplay.sh` 旁边。要求已通过旧 Samba 脚本建立专用账户和选盘记录，即使此前 NTFS 写挂载失败也可预检。仅接受原记录指向的单分区 USB NTFS 盘，须未挂载或仅只读挂在 `/mnt/liteplay-media`。先执行 `bash ~/format-disk.sh --check` 核对容量、卷标和 UUID 末四位。

关闭传输与播放，确认已备份和供电稳定。仅首次执行下列命令。

```bash
cd ~ && bash liteplay.sh stop && bash format-disk.sh
```

输入屏幕上显示的 FORMAT 和末四位，中间留一个空格。如 mkfs 再次询问，确认分区后输入 y。脚本会生成新 UUID，创建卷标 LitePlay，将专用账户设为文件系统根目录属主，验证只读挂载后自动调用 `setup-samba.sh disk` 和 `liteplay.sh disk`。依次确认 SWITCH、WHOLE，再选择媒体盘。新库需要重新配对，原 Samba 密码保持不变。

如显示已创建 EXT4 后中断，先用 `lsblk -f` 核对，勿再格式化。已只读挂到原位置时，按中断阶段从 `bash ~/setup-samba.sh disk` 或 `bash ~/liteplay.sh disk` 继续。重启后用 `bash ~/setup-samba.sh && bash ~/liteplay.sh`。

## 可选的 Windows 和 Mac 文件共享

适用于已经用 NTFS3 或 EXT4 将 USB 数据分区只读挂到 `/mnt/liteplay-media` 的树莓派。EXT4 要求卷根目录属主为专用账户、属组为播放器用户的主组。脚本只调整匹配的卷根目录到 2750，不递归修改已有文件。首次操作前备份重要文件，暂停播放和扫描，退出硬盘目录。将独立脚本 `setup-samba.sh` 复制到用户主目录，用原来的普通用户执行。

```bash
cd ~
bash setup-samba.sh
```

1. 核对容量、分区 UUID 末四位和家庭网段。整盘共享输入 `WHOLE`，仅共享 Media 子目录时运行 `bash ~/setup-samba.sh media` 并输入 `YES`。若缺 Samba，脚本会另请你输入 `INSTALL`，再通过系统包管理器安装。安装可能启动并启用 Samba 服务。脚本不修改路由器、防火墙、fstab 或 systemd 单元。
2. 为新账户 `liteplay-smb` 输入两遍独立密码。此账户不能登录终端。脚本保留其他 Samba 共享，备份配置到 `/var/lib/liteplay-samba/`，遇到已有的同名共享会停下。新共享要求 SMB 加密，限制为选定家庭网段和专用账户，允许读写和删除其中的文件。旧有 Samba 共享仍遵循各自的权限设置。
3. 在 Windows 资源管理器地址栏粘贴脚本显示的 `\\树莓派IP\Media`，或用 Mac 访达连接 `smb://树莓派IP/Media`。用 `liteplay-smb` 及新密码登录。先复制一个测试文件核对。Samba 可能需要几分钟重新读取配置，若服务未运行按脚本提示手动启动。
4. 共享名始终是 Media，整盘模式指向根目录，media 参数只共享根下的 Media 文件夹。不会移动原有文件。播放器的扫描范围和共享写入权限分开配置。

脚本将同一分区挂到仅专用账户能进入的 `/run/liteplay-samba/disk`，再[只读绑定](https://man7.org/linux/man-pages/man8/mount.8.html)回原媒体根。LitePlay 仍使用原路径、配对和进度。挂载忙时不强卸，NTFS 拒绝写入时不强制修复。如果遇到忙提示，先关闭播放、扫描和传输，再执行 `bash ~/liteplay.sh stop`，重试完成后重新启动播放器。

**重启树莓派后**，按共享范围先执行 `bash ~/setup-samba.sh` 或 `bash ~/setup-samba.sh media`，再执行 `bash ~/liteplay.sh`。脚本记住原分区 UUID，只恢复该盘。日常无需再次设置密码。`bash ~/setup-samba.sh password` 可更改共享密码，`status` 检查挂载状态。先关闭正在使用的共享和播放器，再用 `bash ~/setup-samba.sh stop` 撤下可写挂载并恢复原只读挂载。此操作保留 Samba 配置和账户，不停止其他共享。拔盘前仍需正常卸载或关闭树莓派。

**更换共享盘** 时先停止播放器和文件传输，再执行 `bash ~/setup-samba.sh stop`，正常卸载旧盘。将新 USB NTFS3 分区只读挂在同一位置，执行 `bash ~/setup-samba.sh disk`，核对目标后输入 SWITCH 和 WHOLE。该操作允许原共享账户读写整个新盘。播放器需要单独执行 `bash ~/liteplay.sh disk`。共享脚本独立校验系统保存的卷记录，不会根据播放器配置自动更改写权限。

## 手动部署与开发测试

面向 64 位 Raspberry Pi OS。测试包只包含服务端、独立测试程序、40 秒 1080p H.264 无声合成样本、服务配置示例、本说明与校验清单。手机和电视沿用原来的应用。程序不会自动挂载硬盘、安装系统服务、调整供电或修改路由器及防火墙。

## 1. 不接硬盘先验证

把 `LitePlay-M9-Pi4-arm64.tar.gz` 复制到树莓派的用户主目录，使用普通用户执行。解压到新建的临时目录，保留这个终端。若 `uname -m` 不是 `aarch64`，不要运行这个包。

M9 已内置管理中心、监控和多目录选择，只需部署这一版。旧版升级前先停服并备份整个 `-data`。校验新包后替换 `liteplay`，保持原媒体根路径和数据目录可保留配对和进度。M8 已选的单目录继续按原来的方式展示，修改目录选择后使用新首页。回退请在停服后恢复备份和原参数，旧程序不支持多目录限制。

```bash
uname -m
work=$(mktemp -d)
tar -xzf "$HOME/LitePlay-M9-Pi4-arm64.tar.gz" -C "$work"
cd "$work"
sha256sum -c SHA256SUMS
./liteplay-test -test.v -test.run '^(TestSources|TestAdminBoundary|TestCatalogScope|TestCatalogCount|TestPlaybackMetrics|TestPiTelemetry|TestSMARTParsing|TestLinuxVolumeGuard|TestLinuxControl|TestDriveFailureStatus|TestSegmentIndex|TestReconnectSoak)$'
```

校验清单和测试都通过后，先在本机启动。独立测试自建临时库，用模拟的卷标识验证错盘处理，不访问实际媒体盘。

```bash
./liteplay -media "$work/Samples" -data "$work/state"
```

另开一个终端执行 `curl -fsS http://127.0.0.1:8080/health`，应看到 `media_available` 为 true。用 `hostname -I` 查看树莓派地址。回到原终端按 Ctrl+C 停止服务。仅在可信家庭网络下，替换下面的私网 IPv4 再启动。

```bash
pwd
./liteplay -media "$work/Samples" -data "$work/state" -lan 192.168.1.100 -control
```

在另一个终端以同一用户进入上面 `pwd` 显示的目录，然后执行以下命令。

```bash
./liteplay ctl admin
```

用手机或电脑访问 `http://192.168.1.100:8080/admin/`，替换成树莓派的地址。输入八位管理码，查看磁盘、运行时间和已授权设备。管理码限用一次、两分钟过期、最多试错五次。仅保留一个管理员会话，退出、重新登录、重启服务或满 24 小时即失效。

点“添加设备”，把树莓派的 IPv4 和六位配对码输入手机或电视。每台设备单独生成一次。也可继续使用 `./liteplay ctl pair`。管理码与配对码不能混用，不要将其输出到日志。HTTP 为明文，只在可信局域网使用，不做公网端口转发。

播放样本，拖到约 20 秒处暂停，退出后在另一台设备检查续播。用 `./liteplay ctl devices` 查看设备编号。试验撤销时用 `./liteplay ctl revoke 编号`，新请求应返回 401。省略 `-control` 时直接在运行服务的终端输入 `pair`、`devices`、`revoke 编号`。省略 `-lan` 时只监听回环，不启用配对管理。

## 2. 核对硬盘与挂载

先备份重要数据，使用合成样本所在的独立测试目录做验收。不要格式化已有硬盘。按实际文件系统将媒体分区只读挂载到固定目录，例如 `/mnt/liteplay-media`。用下面的命令检查。

```bash
lsblk -o NAME,SIZE,FSTYPE,UUID,MOUNTPOINTS
findmnt -T /mnt/liteplay-media -o SOURCE,TARGET,FSTYPE,OPTIONS
ls -l /dev/disk/by-uuid/
```

核对容量、分区、挂载目标和 `ro` 选项。使用文件系统 UUID，大小写与链接名一致。不能使用硬盘外壳序列号、PARTUUID 或随插拔变化的设备名。支持常见的 ext4、内核 ntfs3 和 exFAT 直接挂载。对于 ntfs-3g 等 FUSE 挂载，设备号可能无法对应，此时按离线处理。若系统看不到 UUID 链接，先核对挂载方式。不要为绕过报错而让正式服务指向空挂载点。

将下列示例的 UUID、路径和地址替换成实际值。先停止试播进程。正式库和测试库分开，数据目录留在系统盘，正式运行时程序也应放到系统盘的固定目录。

```bash
./liteplay -media /mnt/liteplay-media -shared-only -volume-uuid ABCD-1234 \
  -data "$HOME/.local/share/liteplay" -lan 192.168.1.100 -control
```

**多目录部署请保留 `-shared-only`。** `-media` 指向允许管理员浏览的共同上级目录，示例使用整个媒体分区。此选项禁止共享根目录本身。新库或原来共享整个根的库会从空列表开始，已经选择过的子目录仍保留。未加此选项的新库沿用旧版行为，默认共享整个根目录。请勿将操作系统根目录设为媒体根。

重新执行 `./liteplay ctl admin`，在管理页进入「媒体库 → 管理目录」。勾选任意多个文件夹，点击名称进入更深一层，跨层选择会保留。比如选择 `movies`、`series`、`收藏/演唱会`，保留其他文件夹不选。点「保存并扫描」，再刷新播放器，首页就有这三个入口。文件夹名称和层级由你决定，不需要事先整理成固定结构。

从 Mac 迁移、改变 `-media` 路径（例如从 `/mnt/liteplay-media/Movies` 改成 `/mnt/liteplay-media`）或改用全新数据目录时需重新配对。旧库的进度不会自动迁移。只在管理页增删目录不会更换库。某些文件系统（如 exFAT）重挂后可能重新分配文件标识，因此要实测重挂后的 ID 与续播。

服务只在请求时检查卷。盘未挂载或身份不符时，健康检查会显示离线，目录和已知视频取流返回 503。系统将正确分区重新挂回原位置后，新请求可恢复。播放中断后需重新打开影片。服务本身不执行重挂。

## 3. 可选的 systemd 后台运行

测试包内的 `liteplay.service` 是模板。先核对下面的条件，再决定是否由管理员手动启用。模板默认只绑定回环地址。

- 使用专用非 root 用户 `liteplay`，确保该用户可进入并读取媒体目录。将程序放到 `/opt/liteplay/liteplay`，权限 0755，由管理员维护。媒体盘使用固定挂载点，允许无盘启动。
- 替换模板中的 `REPLACE_UUID` 和媒体根目录，保留 `-shared-only`。需要局域网时才取消第二行 `Environment` 配置的注释并替换 IP。地址应属于本机私网网卡。模板用 `StateDirectory` 创建 `/var/lib/liteplay`，与前台示例的个人库独立。后续保持媒体和数据路径不变。
- 模板以 0644 权限放到系统服务配置目录。用 `systemd-analyze verify /etc/systemd/system/liteplay.service` 校验。按需由管理员手动加载启用，避免与前台进程同时运行。核对重启后服务和只读挂载情况。
- 已启用局域网和后台管理时，用 `sudo -u liteplay /opt/liteplay/liteplay ctl admin` 获取管理码。若用前台模式启动服务，在运行服务的终端输入 `admin`。设备管理也可以继续通过原有命令操作。

## 4. 管理页的监控与媒体库

- **主机状态** 每 3 秒更新一次，页面转入后台后暂停刷新。CPU 使用率需要两次采样。温度、内存、1 分钟负载、欠压和降频会按系统可用数据展示。用服务账号运行 `vcgencmd get_throttled` 检查能否读到树莓派的[当前及本次启动历史标记](https://www.raspberrypi.com/documentation/computers/os.html#get_throttled)。没有读数时检查工具和设备访问权限。没有欠压标记也要检查内核 USB 日志。
- **实时播放** 按最近 15 秒取过视频或上报进度的设备估算活跃数。显示近 30 秒发送量和最近 5 秒平均速率，只统计 LitePlay 视频传输。播放器预缓冲完成后速率可能降到零。Wi-Fi 可以使用，建议先用同一家庭网络的 5 GHz 频段，在实际摆放位置测试拖动、连续播放和多台设备并发。
- **管理目录** 支持随时添加、移除或停止全部共享。选父目录会包含其下所有子目录。父子目录同时勾选时保留最后勾选的一方，请检查已选清单。不同位置的同名入口会显示相对路径。所有设备共用这份清单，重启保留。移除不会删除影片或进度，重新加入原目录可恢复可见性。已打开的流可能继续传输，新请求按新范围检查。部分目录失效时，其他目录仍可用。
- **保存并扫描** 对新清单执行一次递归统计，展示每个共享目录的影片数量、全部视频总大小和格式分布。只读文件信息，每集单独计数，不检查编码。扫描可停止，最长运行 30 分钟，结果只留在内存。重启或增添文件后可点「重新扫描」更新统计。播放器按需列出文件，刷新即可看到新内容，无需等待统计完成。服务不定时扫描。

### 可选的硬盘健康检查

Linux 需要指定 `-volume-uuid`、正确挂载分区，并在系统中提供 `smartmontools` 的 `smartctl`。页面点“硬盘健康”再点检查才会尝试读取。支持直接连接的常见 sd 和 NVMe 设备，USB 桥接芯片需要支持 SMART 透传。根据设备返回值展示整体健康、温度、通电时间、重映射和待处理扇区。程序通过 [smartctl 的只读查询](https://manpages.debian.org/trixie/smartmontools/smartctl.8.en.html) 尝试跳过待机盘，自动识别设备仍可能唤醒硬盘。不会启动自检、调整休眠或自动定时检查。

服务账号通常没有裸盘访问权。请保持网页服务以普通用户运行，不要给它授予 sudo 或整盘读写权限。需要读数时，可由管理员在本机手动生成一次快照。先确认安装位置和程序均由 root 管理且其他用户不可写，使用已经核对来源与校验值的程序。把示例 UUID 替换为媒体分区 UUID。

```bash
sudo /opt/liteplay/liteplay smart-snapshot ABCD-1234
```

再从网页点击检查。直接查询因权限或设备支持失败时，会尝试读取一小时内有效的快照并显示采集时间。快照位于 `/run/liteplay-smart-UUID.json`，本机用户可读，仅包含状态、时间和数值，不含硬盘序列号和原始输出。快照过期后按需重新生成。无法读取不代表硬盘健康，缺少这些可选工具不影响直传播放。

## 5. 实机验收

- 用测试盘做冷启动、休眠唤醒、连续播放与反复跳转，观察 `vcgencmd get_throttled` 和 `journalctl -k -b` 中是否有欠压、USB 重置、掉盘或 I/O 错误。无欠压标记仍需检查 USB 日志。异常时先停止试验，排查线材和供电。
- 结束取流后正常卸载测试盘再重挂三次，验证残留空目录或错卷不会显示原库，重挂后目录、进度、设备授权是否仍在。如需长测，在解压目录执行 `LITEPLAY_SOAK=8h ./liteplay-test -test.v -test.run '^TestReconnectSoak$' -test.timeout 9h`。这是临时库模拟测试，不能证明 USB 供电稳定。
- 手机和电视原画直传无需安装 FFmpeg。iPad Safari 播放 MKV 时需准备支持 fd 输入的 FFmpeg 和 ffprobe。用 `ffmpeg -protocols` 与 `ffprobe -protocols` 核对输入列表，再实测长片首次打开、重开、跳转和音画同步。重开可复用分片时间索引，首次探测仍可能超时。

## 从源码交叉构建

使用仓库指定的 Go 工具链，在 `server` 目录执行。将输出路径换成项目外的目标目录。

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o "$HOME/liteplay" .
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -trimpath -o "$HOME/liteplay-test" .
```

仓库内的 `deploy/linux/liteplay.sh` 是启动模板，单独使用时需要同目录的 `liteplay`。构建内置程序的单文件发行版时，在仓库根目录运行下面的命令，输出路径须尚不存在。

```bash
python3 deploy/linux/build-launcher.py "$HOME/liteplay" "$HOME/liteplay.sh"
```

需要一并打包共享脚本时追加 `--samba-output "$HOME/setup-samba.sh"`。输出使用新路径。两份脚本都不含具体硬盘标识。
