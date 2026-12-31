# LitePlay 开发交接

适用基线为 `main` 的 `194a4f5`。树莓派 2012、Windows 0.10.1.2012、Android 0.9.1+17 是同一轮交付。后续提交以 [STATUS.md 末尾](../STATUS.md) 和当前代码为准。安装、升级、配对和故障恢复见[部署指南](DEPLOYMENT.md)。

当前目标是让用户先稳定使用一段时间。接到具体问题后再改动，不主动迁移中转、升级依赖或重做界面。

## 可直接交给下一位 AI

> 用中文协作。先读仓库根目录 STATUS.md 的开头和最后两节、当前用户任务、AGENTS.md 及 docs/AI_HANDOFF.md。检查 git status、当前分支和最近提交，保留用户工作。说清楚本次影响哪些端、如何复现、如何验收，然后完成最小可运行改动。在项目外用临时目录、合成片源和独立数据库验证。不要接触真实片库或线上凭据，不要擅自部署、改系统服务、网络策略或 Docker。把命令、结果、失败、实机待测和下一步记入 STATUS.md。只在用户要求时打包、提交、推送或部署，分别报告结果。

[首次任务](../FIRST_TASK.md) 描述已完成的 M1。[路线图](ROADMAP.md)、[架构](ARCHITECTURE.md)、[API](API.md) 和[数据库](DATABASE.md)含早期设计。遇到版本差异，核对下表中的实现、测试和最近的交接记录。

## 先理解四个运行位置

| 位置 | 承担的工作 | 不应做的事 |
| --- | --- | --- |
| 树莓派 4B，Linux ARM64 | 读媒体盘、管理配对与进度、接收文件、生成流畅版、回收原片 | 给播放进程整个媒体盘的写权限 |
| Windows x64 | 单个 LitePlay.exe 内含播放器、搬移界面与本机 Go 引擎 | 把源文件清理逻辑放到云端，或要求用户启动两个应用 |
| 安卓 | 使用共享 Flutter 播放代码，支持直连、中转、画质选择和授权删除 | 把无删除授权的旧设备自动升级为可删除 |
| Ubuntu x64 测试机 | 运行独立中转，转发加密数据 | 存片、转码、启动 Docker、复用生产机或接管现有服务 |

观看路径为客户端优先连接家庭播放服务，异地经中转读取树莓派。搬移路径为 Windows 主动选文件，经中转交给树莓派接收助手。管理页只在家庭网络使用。端口及中转重启见[部署指南](DEPLOYMENT.md)。

## 按问题找代码

以下路径均从仓库根目录开始。

| 任务 | 先看这里 | 重点核对 |
| --- | --- | --- |
| 常驻版启动、升级、挂载 | `deploy/linux/host/{install,boot,agent}.py`、`deploy/linux/setup-samba.sh`、`server/main.go` | 首装、稳定启动器、可升级程序和权限分工 |
| 网页管理 | `server/panel.go`、`server/admin.go`、`server/web/host/`、`server/web/admin/`、`server/verify-panel.cjs` | 8443 管理入口、页面代理、管理员会话、移动端布局。`server/web/app.js` 属于网页播放器 |
| 媒体索引、直传、断点 | `server/{library,sources,catalog,http,store,volume}.go` | 根目录约束、卷身份、Range、文件变更、SQLite 及进度冲突 |
| 配对和远程播放 | `server/{access,live,remote,move_pair}.go`、`server/internal/relay/`、`server/cmd/liteplay-relay/` | LAN、远程路由和撤销都要测。中转与家庭端分开发布 |
| 手机与共享播放器 | `client/lib/{api,pairing,library,watch,session,remote_buffer,relay}.dart` | 直连优先、预读、拖动取消、续播、授权状态刷新 |
| Windows 合并应用 | `desktop/lib/main.dart`、`desktop/pubspec.yaml`、`move_ui/lib/`、`move_ui/windows/` | desktop 同时引用 client 和 move_ui。注意切换标签页、托盘隐藏与彻底退出 |
| 搬移与源端清理 | `server/cmd/liteplay-move/`、`server/internal/{movehost,moveproto,movesource,movesink,winvault}/`、`server/move*.go` | 批次状态、幂等、收据和源文件身份。参照[协议](MOVE_CONTRACT.md)及[验收](MOVE_ACCEPTANCE.md) |
| 转码 | `server/rendition*.go`、`server/relay_probe.go`、`server/web/host/panel.js` | 队列、空间、FFmpeg、设备画质、媒体读取与测速分别定位 |
| 授权删除、恢复 | `server/recycle.go`、`server/vault_linux.go`、`server/internal/movesink/vault_linux.go`、`server/store.go` | 授权按设备及媒体卷区分。远程入口还要检查 `remote.go`，客户端入口在 `library.dart` |

## 不可破坏的行为

1. **保护源文件。** 播放服务通过只读入口读盘。写入由独立接收助手验证挂载实例、卷及 `.lpmove-keep` 归属后执行。不要把绝对路径交给客户端，不接受客户端任意指定服务器路径。盘离线、目录没权限或扫描不完整时，不能据此判定原片已删除。
2. **区分三种删除。** Windows「搬移」在整批发布、回执与源身份复核后才可清理本机源文件。「仅复制」保留源文件。播放器「删除视频」只针对授权的单个原片，按索引 ID 发起，需确认，移入同盘回收站 7 天。转码页「清理副本」只处理生成物。三者不能共用一个直接删除接口。
3. **区分三个保留策略。** 原片回收站在服务启动和每 15 分钟检查到期项，身份不匹配时不删，恢复不覆盖。搬移失败或中断的未发布暂存有独立的 7 天策略，手动暂停会保留。转码副本按配额、手动清理及完整扫描管理。不能整目录清空隐藏区。
4. **保留原画和进度。** LAN 自动选原画，远程自动优先已完成的流畅版。副本使用独立标识和字节范围，不能在同一个 Range 响应中切换文件。画质切换沿用原片进度。旧版系统卡副本迁移要先回读校验并持久化队列，再释放旧文件。新副本不可退回系统卡。
5. **分离权限。** 联合配对授予播放和搬移，删除需另行授权。Windows 重启沿用原用户凭据。测试撤销时要分别检查播放、接收、删除。修改接口时同步核对局域网路径、远程白名单、管理入口及客户端。
6. **保护用户数据。** 不上传影片，不把私钥、绑定文件、令牌、真实片名、观看历史、数据库、缓存、绝对路径或内网配置写入 Git、日志和截图。不要在真实绑定上运行第二个家庭端。`releases/`、`.workbuddy/` 和 `.codex-attachments/` 保持忽略。

## 在新工作区验证

首次接手从[全新开发环境](DEPLOYMENT.md#全新开发环境)开始。按本次任务选择 Go 服务端、Flutter 客户端或打包工具，先跑通最小测试，再按下方清单验证改动。普通开发无需签名私钥、SSH 私钥或线上中转凭据。

从仓库根目录运行。先看 [AGENTS.md](../AGENTS.md)。Windows 使用 PowerShell 7，核对 Go 1.26.12、Python 3.10+、Flutter 及 FFmpeg。工具路径按所用电脑配置。已有本机工具链时可对当前会话执行 `$env:Path = "$HOME/tools/go1.26.12/go/bin;$HOME/tools/flutter/bin;$env:Path"`。

```powershell
git status --short --branch
git log -3 --oneline
go version
python --version
flutter --version
ffmpeg -version
ffprobe -version
```

按改动选测试，每条单独检查退出码和测试是否跳过。Go 命令使用 `-C server`，仓库根目录没有 Go 模块。缺少某个平台的环境时，继续验证其他部分。配对测试使用本机回环端口 18083，避免与其他测试争用。普通回归不要设置 `LITEPLAY_CANDIDATE_LINK`，不要让测试连接在线家庭实例。

```powershell
$env:CGO_ENABLED = '0'
go -C server test -p 2 -count=1 -short -timeout=360s ./...
go -C server vet .
go -C server test -count=1 -run '^TestRendition' -v -timeout=150s .
go -C server test -count=1 -run '^Test(UnifiedDesktopPair|MovePairCode|DesktopPlaybackPair)$' -v .
node --check server/web/host/panel.js
git diff --check
```

- `-short` 跳过真实 FFmpeg 集成。单独检查 `TestRenditionFFmpeg` 有无执行。Windows 无法覆盖 Linux 文件描述符传递、跨挂载限制和暂停信号。
- 改管理页时需 Node 能解析 `playwright`、本机安装 Chrome。在单独的 PowerShell 会话设置 `$env:LITEPLAY_BROWSER_TEST='1'`，运行 `go -C server test -count=1 -run '^TestHostBrowser$' -v -timeout=185s .`。测试使用临时回环站点。并发重负载下遇到登录超时，先单独重跑并记录两次结果。
- Flutter 首次还原依赖时按 `client`、`move_ui`、`desktop` 的顺序在各目录运行 `dart pub get --enforce-lockfile`（先配置 `FLUTTER_ROOT`）。不要为消除工具提示批量升级依赖。锁文件冲突时先核对 Flutter 版本及 path 依赖。

```powershell
Push-Location client
flutter test --no-pub -r expanded
dart analyze lib test
Pop-Location
Push-Location desktop
flutter test --no-pub -r expanded
dart analyze
Pop-Location
```

在 Linux 或 WSL 的仓库根目录用 Linux 版 Go 执行以下测试。已有树莓派发行包时再执行第二条，用临时环境模拟常驻版。只交叉编译不会执行测试。

```bash
CGO_ENABLED=0 go -C server test -count=1 -v -run '^Test(RenditionLinuxPause|RenditionQueue|RenditionMigration|VaultLinux)$' .
LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py
```

## 发版和交付

- [构建入口](../build.py)分端调用 `move_ui/build-portable.ps1`、`client/build-android.ps1`、`deploy/linux/build-appliance.py` 及中转打包逻辑。`deploy/publish.py` 更新各端产物和校验清单。按[部署指南](DEPLOYMENT.md)准备签名与中转地址，普通开发无需线上材料。
- 升版核对 `client/pubspec.yaml` 的版本和构建号、`desktop/pubspec.yaml`、`desktop/pubspec.lock` 中的 client 版本及 `move_ui/windows/bundle/version.rc`。树莓派用独立的递增整数。涉及 Windows 原生代码必须完整构建，`-DartOnly` 可能复用旧 DLL。
- `python -B build.py` 按 Windows、Android、树莓派、中转依次发布到本机，某端失败不会撤销之前已成功的端。发布会替换同类旧文件，需保留时提前在项目外归档。不要把打包成功写成实机通过或线上已更新。
- 交接记录至少包含目标、影响端和版本、实际命令与环境、通过及失败、遗留风险、实机待测、下一步。提交前核对 `git diff --cached --stat` 与 `git diff --cached --check`，只加入本次修改。推送后比较 `git rev-parse HEAD` 和 `git ls-remote origin refs/heads/main`。
- **现阶段最有价值的验证**是在真实 Pi 4B 上用可丢弃样片检查可写共享、2011 副本迁移、转码时温度和速度、断盘恢复。两端分别检查 Wi-Fi 原画、外网流畅版、拖动和续播，再验证删片与恢复。Windows 和 WSL 合成测试不能替代这些结果。
