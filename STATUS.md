# 开发交接

[AI 接手指南](docs/AI_HANDOFF.md) · [安装、升级与验收](docs/DEPLOYMENT.md)

最新进度见文末。树莓派 2012、Windows 0.10.1.2012 与 Android 0.9.1 支持[删除原片与 7 天回收站](README.md#客户端删除和恢复)和存放在移动硬盘上的[远程 1080p 副本](README.md#远程播放用的-1080p-副本)，保留一次配对和暂存回收。见[Windows 使用说明](README.md#windows-看片和搬移)、[打包说明](README.md#构建和发布)和[中转切换](docs/MOVE_MIGRATION.md)。

M1 至 M4 代码已交付。用户已用上一阶段家庭测试包在 2015 年 MacBook Air（macOS 12.x）和手机上验证样本播放、进度拖动及断点续播。M5 已实现 macOS 客户端工程、Intel Mac 服务端部署示例、外接盘重连和稳定性测试。默认只监听本机。Mac 原生构建、真实挂载、登录启动及整夜运行仍待验收，见 [Mac 指南](docs/MACOS.md)。电视旧版已安装并配对，用户反馈进入媒体库后方向键无响应。Android 0.5.1 已调整电视目录焦点，待电视复测。用户确认手机亮度和进度拖动正常。0.5.2 已将手机右侧纵滑改为直接调节系统媒体音量。用户反馈播放过程中会自动息屏，0.5.3 已启用 Android 播放亮屏，待实机复测。iPad Safari 尚待实测反馈。

项目启动时已准备规格和测试要求，尚无应用代码。电视疑似雷鸟鹏系列，影片暂按 1080p 设计，实际型号、编解码、iPad 型号均待验证。
每轮追加日期、里程碑、变更、实际执行命令和结果、阻塞、待测设备、下轮第一步。

## 2026-12-24 · M1 本地视频服务与断点续播

### 环境与交付

- Windows 10 x64，版本 10.0.19045，PowerShell 7.7.0。通过 `Get-Command`、`git --version`、`ffmpeg -version` 和 `ffprobe -version` 检查环境。Git 2.53.0.windows.1，FFmpeg 和 ffprobe 均为 9.0.1。原目录没有 Git 元数据，已执行 `git init`，未提交或推送。
- 初始 PATH 无 Go。从 go.dev 获取 Windows amd64 压缩包，核对官方 SHA-256 后解压到 `$HOME\tools\go1.26.12\go`。只在命令会话中设置 PATH，`go version` 返回 `go1.26.12 windows/amd64`。Flutter、Dart 命令均未找到，无法运行 `flutter doctor`。M1 无此依赖。
- 在 `server` 下执行 `go mod init liteplay/server`、`go get modernc.org/sqlite@v1.64.0`、`go mod tidy`。版本和校验值已写入 go.mod、go.sum。Windows 文件标识和路径解析使用 `golang.org/x/sys v0.49.0`。
- 实现健康检查、按需列目录、自然排序、持久化 ID、GET/HEAD 流、Range、进度读写和继续观看。目录通过 `os.Root` 只读访问。SQLite 事务比较版本，冲突返回 409 和当前记录。媒体目录离线不清库，重连重新打开。文件替换依据文件标识、大小和修改时间判断，不能识别保留这三项的原地改写。
- [README](README.md) 已提供启动、构建及 [PowerShell 自动验收](server/verify.ps1) 命令。测试仅使用临时样本和数据库，未使用原始视频。没有调整路由器、防火墙、系统服务或符号链接权限。

### 实际验证

以下命令在 `server` 下运行，Go 目录已加入当前终端 PATH。

| 命令 | 结果 |
| --- | --- |
| `go test store.go store_test.go library.go -run TestStore -v` | 通过，覆盖稳定 ID、冲突和替换 |
| `go test library.go store.go media.go key_windows.go store_test.go media_test.go -v` | 通过，覆盖中文、空格、自然排序和目录隔离 |
| `gofmt -w .`、`gofmt -l .` | 已格式化，复查无输出 |
| `go test -v -count=1 ./...`、`go test ./...` | Windows 通过，9 项通过，1 项权限跳过。目录联接实测通过 |
| `go vet ./...`、`go mod verify` | 通过，依赖校验返回 all modules verified |
| `go test -c -o $out .` 后用 `wsl.exe -d Ubuntu --exec $linuxPath '-test.v'` | GOOS=linux，CGO_ENABLED=0，临时测试程序在 WSL Ubuntu x86_64 上 10 项通过，含文件和目录符号链接 |
| `pwsh -NoProfile -File .\verify.ps1` | 实际启动并强制重启临时构建的 Windows 进程，两次均确认 8080 只绑定 127.0.0.1，部分内容、ID、1395000/3150000 毫秒、版本 1 及样本哈希均符合预期 |
| `go build -trimpath -o "$out\liteplay.exe" .`、`go build -trimpath -o "$out\liteplay-darwin-amd64" .` | 输出目录为 `$env:LOCALAPPDATA\LitePlay\bin`。分别设置 GOOS=windows、darwin，`go version -m` 确认均为 amd64、GOAMD64=v1、CGO_ENABLED=0 |

HTTP 测试覆盖子目录、未知 ID、越界路径、完整 GET、HEAD、首尾范围、206、416、MIME、响应长度和 5 GiB 以上偏移的稀疏文件读取。进度测试覆盖非法参数、并发写入（1 成功、7 冲突）、主动回退、95% 阈值、继续观看排序、重启、模拟离线和空目录、重连与源文件字节不变。

### 失败及修复

- 初次单测引入尚未实现 HTTP 处理器的入口，编译失败。已将初始化逻辑拆到 library.go，模块和完整服务均已复测。
- 首次 Windows 联接测试发现数据目录可经联接别名落入临时媒体目录。已改用 Windows 句柄解析最终路径，在创建数据目录前拒绝重叠。已清理本轮失败残留的临时数据库，回归测试通过。
- Windows 当前用户无创建普通符号链接的权限，`TestSymlinkEscape` 跳过。WSL 首次执行时 PowerShell 拆分了 `-test.v`，为参数加引号后通过。WSL 提示 systemd 用户会话未启动，不影响直接执行测试程序。Windows 原生普通符号链接仍需有权限的环境复验。

### 待测与下一步

- M1 无阻塞。模拟字节不能证明 MKV、Remux、音轨或字幕解码能力。手机、电视、iPad、Windows 实际播放和跨端接续均未测。
- 2015 Intel MacBook Air 需先确认 macOS 版本。当前 Go 1.26 构建要求 [macOS 12 或更新系统](https://go.dev/doc/go1.26#darwin)。未实测 Mac 启动、USB 盘拔插或长时间稳定性。
- M2 第一步按 README 安装 Flutter SDK 并运行 `flutter doctor -v`、`dart --version`，核对 Windows 桌面工具链，再实现目录浏览、MKV 播放、进度和冲突处理。配对、鉴权和撤销完成前保持回环监听。

## 2026-12-24 · M2 Flutter Windows 最小客户端

### 交付

- 新增 `client/`。客户端仅连接 `http://127.0.0.1:8080`，使用服务端签发的 ID。提供继续观看、中文目录、上级返回和滚动位置恢复、离线重试、原画播放、音量、进度条、快捷键及可关闭的 3 秒续播回退。
- 播放器接口与 media_kit 实现分开。播放期间每 5 秒保存，暂停、失焦、返回和正常窗口退出也会尝试保存。单会话串行提交进度，遇到 HTTP 409 展示当前进度并停止上报。服务端代码与监听范围未变。
- Windows 10 22H2 x64，PowerShell 7.7.0，Go 1.26.12。校验官方压缩包 SHA-256 后将 Flutter 3.50.4 stable（Dart 3.14.4）和 LLVM-MinGW 20261215 UCRT x64 安装在用户 tools 目录。没有更改系统 PATH、开发者模式、防火墙或服务。Flutter SDK、构建命令和程序位置见 [README](README.md)。
- Windows 可执行程序位于 `%LOCALAPPDATA%\LitePlay\client\LitePlay.exe`，需保留旁边的 DLL 与 data。播放器依赖为 media_kit 1.2.6、media_kit_video 2.0.1、media_kit_libs_windows_video 1.0.11，已保留 pubspec.lock。未提交或推送 Git。

### 实际验证

| 运行位置与命令 | 结果 |
| --- | --- |
| server 下 `go test -count=1 ./...`、`go vet ./...` | 回归通过，Windows 创建普通符号链接的权限限制同 M1 |
| `flutter doctor -v`、`dart --version` | Flutter、Dart 正常，缺 Visual Studio 及 Android cmdline-tools |
| `flutter create --no-pub --platforms=windows --project-name=liteplay --org=com.liteplay --empty` 加临时工程目录 | 成功，仅引入 Windows 工程，保留自写 Dart 代码 |
| client 下 `dart pub get --enforce-lockfile`、`dart format --output=none --set-exit-if-changed lib tool test`、`flutter analyze --no-pub` | 锁定依赖解析成功，8 个文件格式无变化，分析无问题 |
| `flutter test --no-pub -r expanded` | 6 项通过，覆盖回退、并发合并、离线及冲突、中文目录与返回、Esc 等待保存、快捷键与后台写入 |
| `pwsh -NoProfile -File .\build-portable.ps1` 和 `-DartOnly` 增量构建 | 均成功。Flutter assemble 生成 Windows x64 release AOT，LLVM 编译原生宿主及插件 |
| `pwsh -NoProfile -File .\verify.ps1` | H.264 MKV 640×360 通过 |
| `pwsh -NoProfile -File .\verify.ps1 -SkipBuild -Hevc` | HEVC MKV 1920×1080 通过 |

播放验收使用 FFmpeg 9.0.1 在临时目录生成 30 秒、24 fps、8 位、无声测试图样，ffprobe 确认封装与编码。脚本使用本机 Go 程序、临时 SQLite 和客户端程序副本，替换为独立的 Flutter 验收入口并调用实际播放页及 libmpv。两种样本均验证了时间线前进、内存中的解码帧尺寸和像素变化、5 秒定时保存、跳至约 14 秒暂停、重开约 11 秒续播、并发会话写入后旧会话不覆盖，以及原始测试文件哈希未变。测试程序已退出，临时片源和库已清理。没有读取用户原始视频。

### 失败与修复

- `flutter build windows --release --no-pub` 缺 Visual Studio，`flutter pub get` 下载依赖后因无符号链接权限中断。改用 Dart 包管理与 [便携脚本](client/build-portable.ps1)，不依赖插件链接。标准 MSVC 路径未验证，若需使用，按 [Flutter Windows 文档](https://docs.flutter.dev/platform-integration/windows/setup) 安装 Visual Studio 的“使用 C++ 的桌面开发”工作负载并准备符号链接权限。
- 初次 LLVM 编译遇到 D3D 头冲突、字符串常量转换、缺少 iterator 和重复链接。已限定 D3D11、在临时编译副本调整参数类型并按 Flutter 模板选择源文件。PowerShell 拆分带点参数的问题用完整引号解决。未修改 SDK、Pub 缓存源码。
- 初次静态分析提示旧 Material 导入弃用，改用 material_ui。首次播放器组件测试没有显示预期的冲突提示，改为从模拟请求收集版本并在测试主体断言，保存逻辑只捕获接口错误。修复后测试通过。对 HEVC 追加动态尺寸校验后再次执行两组播放验收通过。
- 自动审批拒绝了递归清理临时工具目录的命令。已单独核对并清除 LLVM 下载压缩包，`%TEMP%\liteplay-tooling` 中保留约 83 MiB 构建副本，不含片源或观看记录。

### 待测与下一步

- 当前无 M2 交付阻塞。自动化解码不能证明实际屏幕观感、硬解路径、长片稳定性或音画同步。用户自有 MKV/Remux、DTS、ASS、PGS、多音轨、实体设备间接续、Intel Mac 部署、Windows 系统关闭按钮触发保存仍待实测。
- M3 首先在回环地址和临时数据库上实现配对、鉴权、撤销与拒绝未配对请求的测试，然后再考虑局域网。Android 构建前需安装 SDK Command-line Tools 并重新运行 `flutter doctor -v`。本轮未向手机部署程序。

## 2026-12-24 · M3 局域网设备与 Android 测试包

### 当前交付

- 确认 GitHub 同名仓库 `limxinhuang/LitePlay` 为公开空仓库。检查暂存文件并通过已有 SSH 配置推送 `main`，M1 / M2 基线提交为 `388d183`。HTTPS 本机未配置凭据。未上传 APK、片源、数据库、签名密钥、设备凭据或编译缓存。
- 服务默认只绑定回环地址。显式传入 `-lan` 才额外监听指定私网 IPv4，局域网所有媒体、进度与健康检查请求都需要有效凭据。本机终端命令 `pair`、`devices`、`revoke 编号` 控制配对与撤销。随机配对码单次有效，2 分钟过期，最多允许 5 次错误。SQLite 存储设备凭据摘要和撤销时间。明文 HTTP 只适用于受信任的家庭网络。
- 新增 Android 配对页、Android Keystore 凭据存储、进度与取流鉴权、设备忘记操作、电视焦点样式、遥控器按键、音轨和字幕选择。遇到撤销后不再重试进度写入。继续保持 409 版本冲突保护。
- Windows 10 x64，PowerShell 7.7，Go 1.26.12，Flutter 3.50.4，Dart 3.14.4，OpenJDK 17.0.18，Gradle 9.5.0，Android SDK 36，Build Tools 36.0.0，NDK 28.2.13676358，CMake 3.22.1。使用已有 SDK 组件和许可记录，在用户工具目录补全 Android 环境。未自动调整防火墙、路由器或系统服务。

### 实际验证

| 运行位置与命令 | 结果 |
| --- | --- |
| server 下 `gofmt -w .`、`go test -v -count=1 ./...`、`go vet ./...` | 13 项通过，1 项 Windows 文件符号链接权限跳过，目录联接测试通过。包括并发配对、过期及限次、拒绝未授权访问、跨会话进度和撤销持久化。额外用 httptest 实际回环 HTTP 服务验证配对、带凭据 HEAD / GET Range 和撤销后 401 |
| server 下 `pwsh -NoProfile -File .\verify.ps1` | 通过，确认默认仅回环、部分读取、重启恢复和样本哈希 |
| `go build -trimpath`，CGO_ENABLED=0，分别设置 windows/amd64 和 darwin/amd64 | 均成功，`go version -m` 确认目标。Intel Mac 程序 SHA-256 为 `9468805c2b568afd3a46148f1bb7e91c059e1bfe05b8beac5a43534344af2713` |
| client 下 `dart format --output=none --set-exit-if-changed lib tool test`、`flutter analyze --no-pub` | 格式复查无变更，静态分析无问题 |
| `flutter test --no-pub -r expanded` | 9 项通过，含请求头鉴权、私网地址限制、撤销后停止写入、模拟遥控器按键与音轨字幕菜单选择、系统返回键 |
| client 下 `pwsh -NoProfile -File .\build-portable.ps1 -DartOnly`、`pwsh -NoProfile -File .\verify.ps1` | Windows 客户端构建和播放回归通过。30 秒临时 H.264 MKV 解码出 640×360 视频帧，定时保存、跳转暂停保存、回退 3 秒续播和冲突保护均通过，样本哈希不变 |
| `pwsh -NoProfile -File .\build-android.ps1` | 生成 0.3.0+3 家庭测试 APK，60,428,787 字节，位于 `%LOCALAPPDATA%\LitePlay\apk\LitePlay-android-test.apk` |
| `apksigner verify --verbose`、`aapt dump badging`、`aapt dump xmltree` 和 APK 文件检查 | v2 签名验证成功，使用本机调试签名。minSdk 24，targetSdk 36，存在手机和电视启动入口，armeabi-v7a 和 arm64-v8a 均有应用、Flutter、libmpv 和辅助库 |

### 失败与修复

- 首次服务端编译缺少 os 导入，补齐后重测通过。遥控器测试最初点按文字时出现命中警告，改用方向键及确认键选择菜单项并通过。
- Android 第一次构建 JVM 申请内存失败。限制单个 Gradle 工作线程、降低堆上限后，仍因 Dart 与 Gradle 同时运行触及系统内存上限。最终将 Flutter AOT 和 Gradle 打包分成两步，复跑脚本成功。首包存在仅带 libmpv 的 x86 目录，已排除并增加两套 ARM 原生库的完整性检查。当前 Gradle 插件仍有旧 DSL 弃用警告，升级至 Gradle / AGP 10 前需验证迁移。

### 待测与下一步

- M3 实机验收未完成。未向手机或电视安装应用，未在实际家庭网络开放端口。无实体遥控器、真实 DTS 音轨及 ASS / PGS 字幕、跨设备 Wi-Fi 接续、后台及断网恢复实测。Windows 单机模拟测试不能替代以上项目。
- 下一步按 [测试说明](docs/TESTING.md) 用临时目录在授权手机与电视分别配对，验证进度、冲突、撤销和重连。2015 Intel MacBook Air 的 macOS 版本、USB 盘重连与实际运行待核对，试运行命令已补充。未开始 M4。

## 2026-12-25 · M4 iPad Safari 与同源网页

### 本轮交付

- 用户决定自行安排实机测试，本轮继续 M4。Go 服务在根地址内置页面，无额外服务和部署依赖。局域网浏览器用六位码配对，HttpOnly 同源会话覆盖目录、原片、分片、字幕和进度接口。管理仍由服务终端完成。默认回环，未开放实际局域网端口。
- 网页提供继续观看、真实目录与滚动位置、倍速、同目录切集、连播偏好、字幕音轨和续播回退开关。按原片毫秒上报，使用与原生端相同的版本冲突保护。
- 兼容 MP4 优先直接播放。ffprobe 从已验证的只读句柄获取编码、时长和关键帧位置。H.264 / HEVC 按请求复制视频流，AAC 可直接复制，其他可解码音轨转 AAC。内嵌文本字幕按需转 WebVTT。没有增加视频重编码。服务端只在内存保留最近一个分片和索引，90 秒空闲回收。限制输出大小、作业并发和运行时间。详见 [README](README.md) 与 [API](docs/API.md)。
- Windows 10 x64，PowerShell 7.7，Go 1.26.12，FFmpeg / ffprobe 9.0.1，Node.js 24.13.0，Playwright 1.62.1，Windows WebKit 26.5，Chrome。hls.js 1.7.5 仅供独立测试页使用。测试在临时目录及回环端口运行，没有读取用户片源或修改防火墙、路由器、系统服务。

### 验证结果

| 运行位置与命令 | 实际结果 |
| --- | --- |
| server 下 `gofmt -w .`、`go vet ./...`、设置 `LITEPLAY_BROWSER_TEST=1` 及测试依赖后 `go test -count=1 -v ./...` | 19 项通过，1 项 Windows 普通符号链接权限跳过，目录联接通过。含 Chrome 实际配对、刷新、取流、暂停保存与撤销，Cookie 写入限制及跨端版本冲突 |
| 配置 LLVM-MinGW 和 CGO 后 `go test -p 2 -race -count=1 ./...` | 通过，无竞态报告 |
| `TestHLSPlayback`、`TestHEVCAACSegments` | 24 秒 H.264 + AC-3 静音轨样本分为 10、10、4 秒，转为 AAC 并输出文本字幕。另一 HEVC + AAC 样本按实际关键帧分为 9.134、9.134、7.753 秒。顺序解码分片与原片对比，分别 576 帧、623 帧哈希全部一致 |
| `node --check web/app.js`、`node verify-web.cjs --hls` | Chrome 实际解码临时 640×360 H.264 MP4。检查定时保存、暂停定位 14 秒后从 11 秒续播、409 防覆盖和窄屏布局。独立 hls.js 测试页跨过 10 秒边界，跳到 23 秒再退至 14 秒，WebVTT 提示生效，30 秒样本播放器报告约 30.083 秒 |
| `node verify-web.cjs --webkit` | Windows WebKit 通过页面操作、画面采样、进度与冲突检查。返回 728×410 显示尺寸，不作为原始解码尺寸证据。该环境未报告原生 HLS 支持 |
| `pwsh -NoProfile -File .\verify.ps1` | 回环监听、206、重启后 1395000/3150000 毫秒进度及样本哈希检查通过，重跑临时目录清理成功 |
| `CGO_ENABLED=0` 下 `go build -trimpath`，分别设 windows/amd64、darwin/amd64 | 两个服务端已更新到 `%LOCALAPPDATA%\LitePlay\bin`，`go version -m` 确认目标。Intel Mac 文件 SHA-256 为 `fd10f64643e4aee90078c3936fee9a8e511026fb4b492977687b168edb140ab4` |
| client 下 `pwsh -NoProfile -File .\verify.ps1 -SkipBuild` | 原生 Windows 客户端连接新服务，640×360 MKV 解码、暂停保存、回退 3 秒、冲突保护和样本校验通过 |

### 失败、修复与限制

- 首轮浏览器用例发现页面变量作用域错误，修正后通过。WebKit 初始超时，改为等待 DOM 准备完成并放宽测试超时。网页配对测试最初用了与监听器不符的 Host，修正测试后，另用独立回环监听器跑通真实浏览器配对。
- HLS 首段音频曾提前约 59 毫秒结束，播放器发生短暂停顿。调整 B 帧重排与预滚的音频时间戳，重测缓冲区覆盖至 29.997 秒，增加停顿与跨缺口跳转检查。
- Windows 曾短暂占用验收程序，脚本已增加清理重试并复测通过。单独清理旧临时程序和本轮试验目录时，执行策略拒绝删除命令。残余合成样本、临时工具和旧测试程序位于系统临时目录，未纳入仓库。
- 未用 iPad、Android 手机、电视或 2015 Intel Mac 实机测试。真实 Wi-Fi、Safari 原生 HLS 分片衔接、锁屏恢复、音画同步、DTS 和 PGS、不同 GOP 的长片及机械盘性能均待用户验证。静音轨只验证封装和编码。测试说明见 [实机清单](docs/TESTING.md)。
- 下一步为 M5，先核对目标 macOS 与工具版本，再准备 macOS 客户端、部署说明及硬盘重连与稳定性测试。本轮未开始 M5。

## 2026-12-25 · 家庭实测反馈

- 用户确认家中 2015 年 MacBook Air 运行 macOS 12.x，具体小版本未记录。使用家庭测试包提供的 65 秒无声样本，手机播放、拖动进度条和断点续播均正常。
- 本次测试期间，用户未观察到明显发热、风扇加速或卡顿。尚未验证真实高清长片的持续负载、音画同步和高码率跳转表现。
- 本轮仅更新实测记录，使用 `git diff --check` 检查文档。未修改程序或重新运行自动化测试。
- 后续可在电视与 iPad Safari 之间验证跨端续播。M5 以 macOS 12.x 为目标运行环境，继续验证外接硬盘重连和长时间运行表现。

## 2026-12-25 · M5 macOS 客户端、服务部署与重连

### 实现

- 在 M4 的基础上加入 Flutter macOS 宿主、播放器原生依赖、本机与配对服务器切换、钥匙串凭据、播放偏好和桌面快捷键。原生目录页收到媒体盘离线响应后每 5 秒重试，读取成功或离开页面后停止。正在播放的连接中断后需重新打开影片。
- Mac 服务端按已打开的目录检查挂载点，可选 `-volume-uuid` 核对外接卷。离线时保留原有进度。增加双监听器退出处理与用户级 [LaunchAgent 示例](deploy/macos/dev.liteplay.server.plist)。默认只监听回环地址，没有安装服务、设置开机项或更改网络配置。
- [Mac 部署与验收指南](docs/MACOS.md) 区分目标机和构建机，保留上一版配对和进度的方法见“启动与保留历史”。所有本轮媒体读写验证仅使用临时模拟数据或合成样本。

### 开发机验证

- Windows 10 x64，PowerShell 7.7，Go 1.26.12，Flutter 3.50.4，Dart 3.14.4，FFmpeg 9.0.1。以下命令分别在 server 或 client 目录执行。
- 服务端运行 `go mod verify`、`gofmt -w .`、`go vet ./...`、设置 `LITEPLAY_BROWSER_TEST=1` 后执行 `go test -count=1 -v ./...`。Windows 共 22 项通过，普通符号链接用例因系统权限跳过，目录联接用例通过。另将 Linux 测试程序交叉编译后在 WSL Ubuntu 执行 `-test.run 'TestSymlinkEscape|TestOffline|TestVolumeGuard|TestGracefulShutdown|TestReconnectSoak'`，5 项通过。WSL 提示用户 systemd 会话启动异常，未影响这些测试。
- 服务端 `pwsh -NoProfile -File .\verify.ps1` 通过。确认默认绑定回环地址、206 范围读取、重启后 ID 与进度版本不变、源文件哈希不变。
- 客户端执行 `dart pub get --enforce-lockfile`、`dart format lib test tool`、`flutter analyze --no-pub`、`flutter test --no-pub -r expanded`。修正首次静态分析报告的缺少大括号后分析通过，12 项测试通过，包括模拟原生凭据、连接选择和掉盘重试。
- 客户端 `pwsh -NoProfile -File .\build-portable.ps1 -DartOnly` 与 `pwsh -NoProfile -File .\verify.ps1` 通过。Windows 播放页实际解码 640×360 H.264 MKV，检查 5 秒保存、拖动、暂停、回退 3 秒续播、进度冲突及合成样本哈希。

### 稳定性与问题记录

- 早期版本用 httptest 运行 8 分钟，完成 1,924 次分段读取、481 次进度写入、49 次模拟重连。最终版本改用正式 HTTP 服务启动及退出逻辑。每轮在临时库中并发四路授权读取和一次进度更新，同时按轮次检查离线、恢复、版本冲突与重启。
- 首次 5 分钟竞态检测期间也在跑桌面播放验收及 WSL 构建，出现一次 PUT 超过 8 秒，随后清理临时 SQLite 时文件仍被占用。已修复失败路径，等待读取和服务退出后再清理，并记录非取流请求等待响应头的最长时间。超时原因未确定，未提高 8 秒阈值。
- 设置 `LITEPLAY_SOAK=5m` 和 `CGO_ENABLED=1`，使用 LLVM-MinGW 执行 `go test -p 2 -race -count=1 -timeout 8m -v -run TestReconnectSoak .`。单独复跑通过，未报告竞态。5 分钟内完成 1,204 次 Range 读取、301 次进度写入和 31 次模拟重连。非取流请求等待响应头最长 2.273 秒。每分钟采样均为 20 个协程，首轮和退出后 Go 堆采样为 1,651,320 和 714,120 字节。短测不能证明整夜稳定。

### Mac 构建结果与待验收

- 使用 `CGO_ENABLED=0 GOARCH=amd64`，分别设置 `GOOS=windows` 和 `GOOS=darwin` 执行 `go build -trimpath`。Darwin 另执行 `go test -c -trimpath` 和 `go vet ./...`。Python 检查两份 Mac 程序均为 Mach-O x86_64，最低系统标记为 12.0。用 plistlib 和 XML 解析检查 launchd 样例、应用配置、权限和 Xcode 文件，用 Git Bash `bash -n` 检查两个 Mac 脚本。
- Windows 上 `flutter build macos` 不可用。使用 `flutter assemble` 指定 `-dTargetPlatform=darwin` 和 `kernel_snapshot_program` 完成 Release 主入口与 Profile 验收入口的 Dart 内核编译。尚未编译 Swift、链接原生播放框架或生成 LitePlay.app。需在有 Flutter、Xcode、CocoaPods 的 Mac 执行 `bash client/build-macos.sh` 和 `bash client/verify-macos.sh /服务端程序绝对路径`。
- 本地测试包 `%LOCALAPPDATA%\LitePlay\LitePlay-M5-Intel-Mac.zip` 共 7 个文件，包含两个 Intel Mac 程序、说明、部署示例与 SHA-256 清单。使用 Python zipfile 和 hashlib 核验压缩包、文件清单、执行权限及哈希通过。压缩包 SHA-256 为 `11d24868c90dc11472346a49aa2528cad33d628052d0ccd020308efbb04cb838`。
- 下一步按 [M5 实机清单](docs/TESTING.md) 在 2015 Intel MacBook Air（macOS 12.x）核对确切系统版本、快速检查与 8 小时独立长测。用外接测试盘正常推出重挂三次，检查真实挂载信息、diskutil、plutil、同名错卷和续播。按需手动验证登录启动和 24 小时运行、休眠恢复、温度与内存。另验收原生播放器的 Intel 兼容性、实际解码、音轨字幕、钥匙串、窗口退出及重启恢复。以上均未在本轮实机验证。

## 2026-12-25 · Android 0.5.1+6 电视遥控与手机播放

- 用户确认旧版电视能安装和配对，进入媒体库后方向键无响应。原页面外层与异步出现的子项争用自动焦点，目录依赖默认焦点遍历。改为主动让媒体库接收方向键和确认键，增加选中框、长列表滚动、横向切换、工具栏与离线重连操作，返回按条目 ID 恢复。Android 根据电视模式、Leanback 和触摸能力选择界面，未报告电视模式也可通过方向键启用遥控。
- 手机新增单击显隐、双击暂停或继续、横屏全屏与返回、左侧调窗口亮度、右侧调播放器音量、横滑预览和松手定位。退出还原窗口亮度，未申请修改系统设置权限。服务端协议与配对存储格式不变。
- Windows 10 x64、PowerShell 7.7、Flutter 3.50.4、Dart 3.14.4、JDK 17.0.18、Android SDK 36、Gradle 9.5.0。在 client 运行 `dart format lib test`、`flutter test --no-pub -r expanded`，19 项全部通过，其中新增 3 项电视导航与 4 项手机手势测试。修复 3 处缺少大括号后 `flutter analyze --no-pub` 通过。
- 测试曾复现首次切换遥控模式后漏掉下一次按键，已改为界面更新后重新获取焦点。横滑中断一度误提交跳转，已在指针取消时丢弃预览。两项均已复测通过。组件测试使用模拟播放器及设备通道，尚未接入用户电视和手机。
- `pwsh -NoProfile -File .\build-android.ps1` 构建成功。Gradle 仍有旧 DSL 和 Kotlin 插件弃用警告。用 `apksigner verify --verbose --print-certs`、`aapt dump badging` 和 `aapt dump xmltree` 核验与 HomeTest-1b052b6 旧版 0.3.0 的包名及签名一致，新版本码 6，v2 签名有效，手机和电视入口均在。首次直接比较 AOT 文件和 APK 内库时因去除调试符号出现差异，分阶段核对合并前后与去符号后入包的 SHA-256，ARM32 和 ARM64 均匹配。
- 本机 `%LOCALAPPDATA%\LitePlay\apk\LitePlay-android-test.apk` 共 60,494,383 字节，SHA-256 为 `db8feab7d91efea1339ed92b42a7ec7d2ad28e28102c5fb1f3158de8ae2c94b0`。另在临时目录用 FFmpeg 生成 65 秒 640×360 H.264 与 AAC 提示音样本，经 ffprobe、完整解码和 volumedetect 检查。新测试包 `%LOCALAPPDATA%\LitePlay\LitePlay-Android-0.5.1.zip` 包含 APK、样本、中文说明与哈希清单，已用 zipfile 验证。原家庭测试包未改动。
- 下一步按 [Android 验收清单](docs/TESTING.md) 在电视与手机覆盖安装，检查配对保留、电视冷启动选中框和按键映射、手机实际亮度和声音、横屏系统栏及续播。若电视仍不响应，记录型号、系统、选中框是否出现、方向键及确认键各自表现。

## 2026-12-25 · Android 0.5.2+7 系统媒体音量

- 用户在手机上确认 0.5.1 亮度和进度手势正常，发现右侧音量受系统当前音量限制。旧版修改播放器内部增益。新版每次右侧纵滑都读取 Android 的 STREAM_MUSIC 档位，按起点和滑动距离调节，回读真实档位显示百分比。使用 MODIFY_AUDIO_SETTINGS。退出播放后保留媒体音量，亮度照旧恢复。电视和服务端逻辑未改动。
- Windows 10 x64、Flutter 3.50.4、Dart 3.14.4、JDK 17、Android SDK 36。在 client 执行 `dart format lib/mobile_player.dart test/client_test.dart`、`flutter test --no-pub -r expanded`、`flutter analyze --no-pub`。22 项通过，静态分析无问题。新增模拟 60% 调至 80%、机身键调节后重新取值、系统限音、异步回调和拒绝写入等检查。
- `pwsh -NoProfile -File .\build-android.ps1` 成功，仍有 Gradle 弃用警告。经 apksigner、aapt 和归档哈希检查，包名、证书与 0.5.1 一致，版本码 7，音量权限、手机和电视入口、ARM32 及 ARM64 库均已核对。APK 共 60,494,423 字节，SHA-256 为 `7a4d916def7824185a2af90cca68b6f8588921ff357d2b0000fc429f120342d1`。新版测试包 `%LOCALAPPDATA%\LitePlay\LitePlay-Android-0.5.2.zip` 复用合成有声样本，已核验压缩包。
- 尚未在手机实际调节音量。下一步用有声样本核对机身键和滑动能否互相接续，分别验证外放、耳机、系统限音及退出后音量保留。

## 2026-12-25 · Android 0.5.3+8 播放防息屏

- 用户在手机上播放 0.5.2 时遇到自动息屏。原视频组件显式关闭 wakelock。现已在 Android 手机与电视共用的 Video 组件中启用，由播放状态控制当前窗口的亮屏标志，普通播放和全屏使用相同逻辑。暂停、播放结束、后台暂停和销毁组件时释放，不更改系统休眠时间。桌面端和服务端保持原样。
- Windows 10 x64、Flutter 3.50.4、Dart 3.14.4、JDK 17、Android SDK 36。在 client 执行 `dart pub get --offline`、`dart format lib/engine.dart test/screen_awake_test.dart`、`flutter test --no-pub -r expanded test/screen_awake_test.dart`、`flutter analyze --no-pub` 和 `flutter test --no-pub -r expanded`。新增 4 个测试用例（含桌面平台变体），共 26 项通过，静态分析无问题。沿用原有 wakelock_plus 与平台接口版本，显式列为测试依赖。真实 Video 组件配合模拟播放事件与亮屏接口，验证播放、模拟 3 分钟缓冲、暂停、结束、后台、恢复播放及退出操作。
- `pwsh -NoProfile -File .\build-android.ps1` 成功，Gradle 仍有旧接口弃用警告。首次临时核验命令有 PowerShell 语法错误，修正后通过。经 apksigner、aapt、DEX 与原生库检查，0.5.3 的版本码为 8，包名和签名与 0.5.2 一致，APK 包含 WakelockPlusPlugin 及 ARM32 和 ARM64 程序。已复制至开发机 `%USERPROFILE%\tmp\LitePlay-Android-0.5.3.apk`，60,494,423 字节，复制前后 SHA-256 均为 `7e197aa393b3b724768873504e9f6badb0a70779dded7332012d1e78d39d6891`。
- 未确认手机端 Syncthing 接收或实机亮屏效果。按 [Android 验收步骤](docs/TESTING.md) 在普通播放和全屏状态下不触摸手机，等待超过系统休眠时长。再暂停并等待自动息屏，检查返回目录、切后台、手动锁屏和播放结束。

## 2026-12-25 · M5 后续评估 · 树莓派 4B

- Windows amd64、PowerShell、Go 1.26.12。在 server 目录设置 `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOPROXY=off`，执行 `go build -mod=readonly -trimpath -o $out .`、`go version -m $out`、`go vet -mod=readonly ./...`，均通过。临时程序为 linux/arm64、GOARM64=v8.0，包含 modernc.org/sqlite v1.64.0。未改服务端、客户端或系统配置。
- 尚未在树莓派运行。Linux 不能传 macOS 专用的 `-volume-uuid`，媒体根路径变化会影响原库续播。下一步在 64 位系统用临时库和合成样本验证手机、电视的 1080p 原画取流、拖动和续播，检查机械盘供电和重新挂载。另测 FFmpeg 与 ffprobe 的 fd 协议、Safari 长片起播和分片耗时。

## 2026-12-25 · M6 树莓派 4B 服务端测试包

- Linux 现支持 `-volume-uuid`，按已打开的目录和 udev 块设备号核对身份。卷不符时按离线响应，已知进度仍可读写。目录和视频打开阶段的 EIO、ENODEV、ENXIO 返回 503。显式使用 `-lan 私网IPv4 -control` 后，可由同一 Linux 用户运行 `liteplay ctl pair`、`devices`、`revoke 编号`。默认仅回环，未在真实局域网监听。只提供 [systemd 模板](deploy/linux/liteplay.service)，未安装服务或改动挂载和网络配置。
- 各平台的 HLS 分片时间边界可复用独立数据目录内的 SQLite 索引。缓存随媒体记录替换而删除，视频分片仍只在内存。未修改客户端、自动迁移旧记录或读取用户片源。媒体库根路径变化需重新配对，Mac 记录暂不自动映射。
- Windows amd64、PowerShell 7.7、Go 1.26.12、FFmpeg / ffprobe、Node、Playwright 1.62.1。在 server 执行 `gofmt -l .`、`go mod verify`、`go vet ./...`、`go test -count=1 -v ./...` 和 `pwsh -NoProfile -File .\verify.ps1`。格式、依赖、静态检查和回环启动、206、重启续播与样本校验通过。普通测试 22 项通过，跳过浏览器和普通符号链接。另配置 LLVM-MinGW、CGO、NODE_PATH、LITEPLAY_BROWSER_TEST=1 后运行 `go test -p 2 -race -count=1 -v ./...`，23 项通过，无竞态报告，普通符号链接因 Windows 权限跳过。覆盖实际 Chrome 配对、合成 H.264/HEVC 分片逐帧核对、索引写入、重启复用及替换失效。
- 设置 `CGO_ENABLED=0 GOPROXY=off`，按目标平台执行 `go build -trimpath`（linux/arm64、linux/amd64、darwin/amd64）、`go test -c -trimpath`（两个 Linux 架构）和 `go vet ./...`（linux/arm64、darwin/amd64），均通过。用 `go version -m` 核对两份 ARM64 文件。Mac 未实机运行。
- WSL Ubuntu x86_64 执行 `./linux.test -test.v`，23 项通过，因缺少 FFmpeg 跳过 3 项，浏览器未启用跳过 1 项。含符号链接、模拟设备号不匹配、失联、重连、Unix 套接字配对及撤销、短测 40 次范围请求与 10 次进度写入。WSL 报用户 systemd 会话启动失败，首次在 Windows 挂载目录验证单元时提示文件权限过宽。将模板副本替换为临时程序路径和测试 UUID 后按 0644 放在 Linux 临时目录，`systemd-analyze verify` 通过。未验证实际开机启动。
- 用 `ffmpeg` 生成 40 秒无声 1920×1080 H.264 测试图，`ffprobe` 和 `ffmpeg -xerror` 完整解码检查通过。在 WSL 运行临时 `python3 smoke.py`，三次启动本机 Linux 服务，验证合成样本完整 GET 和尾部 206、错误 UUID 返回 503、重启 ID 不变、17000/40000 毫秒进度恢复、SIGTERM 正常退出及 SHA-256 不变。测试均在临时目录。
- 开发机 `%LOCALAPPDATA%\LitePlay\LitePlay-M6-Pi4-arm64.tar.gz`，35,961,821 字节，SHA-256 为 `aa8011f5a494a8ffc9df778868b59f3d797f679edcad6fb6ce131d8404407745`。用 Python tarfile 和 hashlib 核对文件清单、ELF 架构、执行权限和各文件哈希均通过。
- 下一步按 [树莓派指南](docs/RASPBERRY_PI.md) 在 64 位树莓派上先用包内合成样本测试，再核实东芝硬盘文件系统、USB 供电、只读挂载、唤醒、重挂后文件标识与续播。FUSE 挂载可能不匹配，exFAT 重挂后文件标识可能变化。树莓派实际播放、长测、Safari 首次起播和索引复用耗时仍待测。

## 2026-12-26 · M7 网页管理中心

- 新增内置 `/admin/` 管理页，前台输入 `admin` 或通过 Linux 同用户 `./liteplay ctl admin` 获取八位管理码。回环管理也要登录。与设备配对各自限次和过期，单管理员会话最长 24 小时，退出、再次登录或服务重启后失效。支持查看地址、运行时间、工具与媒体卷容量，配对、作废、搜索、重命名与确认撤销。只在进入和手动刷新时检查卷，不扫描媒体。最近访问只保存在进程内存。原生客户端、默认回环绑定及数据库结构不变。
- Windows amd64、PowerShell 7.7、Go 1.26.12、Node 24.13、Playwright 1.62.1。server 内执行 `gofmt -l .`、`node --check web/admin/admin.js`、`node --check verify-admin.cjs`、`go vet ./...`、`go mod verify`、`pwsh -NoProfile -File .\verify.ps1` 通过。配置 LLVM-MinGW、CGO、NODE_PATH 和 `LITEPLAY_BROWSER_TEST=1` 后执行 `go test -p 2 -race -count=1 -v ./...`，25 项通过，普通符号链接因 Windows 权限跳过，无竞态报告。设置 `LITEPLAY_ADMIN_WEBKIT=1` 后另跑 `go test -count=1 -run TestAdminBrowser -v .` 通过。
- 首次测试的模拟请求 Host 与测试服务器不符，且提取管理码时包含中文标点，修正测试后通过。Windows WebKit 首次导航超出测试的 8 秒限制，单独设定浏览器导航等待时间后复测通过。Chrome、WebKit 均验证管理登录与刷新、320 至 900 像素页面宽度、配对、改名、撤销确认与取消、登出。额外用 Python 临时目录启动实际 Windows 程序，通过 stdin 获取管理码，验证回环登录、空库、媒体目录离线及退出。未访问用户影片或更改系统配置。
- 设置 `CGO_ENABLED=0 GOPROXY=off`，执行 `go build -trimpath`（windows/amd64、darwin/amd64、linux/arm64）、`go test -c -trimpath`（linux/amd64、linux/arm64）、`go vet ./...`（darwin/amd64、linux/arm64）和 `go version -m`，均通过。WSL Ubuntu x86_64 执行 `./linux.test -test.v`，24 项通过，缺少 FFmpeg 跳过 3 项，未启用浏览器跳过 2 项。WSL 仍提示 systemd 用户会话未启动，直接运行的用例含本机 ctl admin 和管理权限隔离。
- 新包 `%LOCALAPPDATA%\LitePlay\LitePlay-M7-Pi4-arm64.tar.gz` 共 36,030,354 字节，SHA-256 为 `d7d10ecbb3e970df2da662d572d4a81f01ef09ef86d15703f3de9c7890670d7b`。Python 核对原 M6 归档后只复用合成样本，验证新包内 ARM64 ELF、嵌入页面、权限和清单。Windows 与 Intel Mac 程序和测试截图在 `%LOCALAPPDATA%\LitePlay\M7`，旧版本未覆盖。
- 下一步按 [M7 验收](docs/TESTING.md) 在树莓派和手机浏览器实测 Wi-Fi、管理码登录、配对与复制地址、外接盘容量及重新挂载。尚未验证实机供电、Mac 运行、Safari 真机或系统服务启动。

## 2026-12-26 · M8 监控与媒体库管理

- 在原管理中心加入主机和播放监控。可见页面每 3 秒采样，Linux 支持内存、CPU、温度、1 分钟负载和树莓派欠压降频位，Windows 提供 CPU 和内存，macOS 暂无主机数据。活跃数按 15 秒内取流或上报进度的设备估算，速率按 5 秒平均，图表显示 30 秒视频发送量。只在内存中记录设备编号、时间和字节数。
- 新增手动 SMART 查询和 Linux 本机 `smart-snapshot` 命令。网页服务不提权，要求媒体卷 UUID 和挂载一致。仅返回摘要，读取不到时区分缺工具、权限和设备支持等情况。手动统计可取消，按一级目录和扩展名分类。SQLite 新增 library_scope，保留配对和已有进度，切换后旧范围 ID 的取流、进度、播放计划与继续观看受限。选中目录失效时不自动放宽范围。未修改原生客户端。
- Windows amd64、PowerShell 7.7、Go 1.26.12、Node 24.13、Playwright 1.62.1、LLVM-MinGW。在 server 执行 `gofmt -l .`、`node --check`（admin.js、monitor.js、verify-admin.cjs）、`go vet ./...`、`go mod verify`、`pwsh -NoProfile -File .\verify.ps1` 通过。启用 CGO 和 `LITEPLAY_BROWSER_TEST=1` 后执行 `go test -p 2 -race -count=1 -v ./...`，28 项通过，普通符号链接因权限跳过 1 项，无竞态报告。另设置 `LITEPLAY_ADMIN_WEBKIT=1` 运行 `go test -count=1 -run TestAdminBrowser -v .` 通过。
- Chrome 一次在等待目录切换时超时。测试改为先确认候选目录，再断言保存响应 204 和页面回显，`go test -count=2 -run TestAdminBrowser -v .` 连续两次通过。Chrome 和 Windows WebKit 均覆盖管理登录、目录切换、分类统计、临时视频真实取流、活跃设备、速率、320 至 900 像素布局、配对与撤销。
- `CGO_ENABLED=0 GOPROXY=off` 执行 `go build -trimpath`（windows/amd64、darwin/amd64、linux/arm64、linux/amd64）、`go test -c -trimpath`（linux/arm64、linux/amd64）、`go vet ./...`（linux/arm64、darwin/amd64）和 `go version -m` 通过。WSL Ubuntu x86_64 运行 `./linux.test -test.v`，29 项通过，缺 FFmpeg 跳过 3 项，未启用浏览器跳过 2 项。WSL 提示 systemd 用户会话启动失败，未测试系统服务。Linux 监控测试覆盖 /proc 数据、模拟供电标记和 SMART JSON，未读真实硬盘。
- 新整包 `%LOCALAPPDATA%\LitePlay\LitePlay-M8-Pi4-arm64.tar.gz` 大小 36,215,983 字节，SHA-256 为 `d214f0b9561e93a6a45e4fdb7d2899bd093e7ca8881010506d41f7e81fc376fa`。Python tarfile 和 hashlib 校验 M7 包后仅复用合成样本，检查新包 ARM64 ELF、内嵌管理资源、执行权限和文件清单。Windows、Intel Mac 程序与预览图在 `%LOCALAPPDATA%\LitePlay\M8`。旧包保留。
- WSL 下用临时脚本 `python3 sm8.py` 解包，`sha256sum -c SHA256SUMS` 全部通过。用同源码 Linux amd64 程序两次启动临时回环服务，验证管理码登录、未指定卷时 SMART 提示、主机数据、目录保存和重启恢复、影片统计、样本完整取流和字节数一致。
- 下一步按 [M8 验收](docs/TESTING.md) 在 64 位树莓派 4B 上先试合成样本，再测 Wi-Fi 并发、供电和 USB 日志、只读挂载、东芝硬盘 SMART 透传及快照、休眠唤醒和持续播放。ARM64 实机、手机和电视、iPad Safari、Intel Mac 及开机启动均未在本轮验证。

## 2026-12-26 · M9 多目录管理与递归扫描

- 管理中心新增跨层级勾选、移除、清空、保存并扫描。允许选择 `-media` 下任意多个子目录，同名入口以相对路径区分，父子重复选择保留最后一项。播放器首页仅列已选入口，旧 ID 的目录、取流和进度请求按范围过滤，部分离线可继续使用其余目录。停止共享后空库重启不回退。新增 SQLite library_sources，保留 M8 单目录与原库配对、进度。改变启动媒体根会更换库身份。
- 新增 `-shared-only`，树莓派模板启用该参数，新库初始不共享内容且禁止选择整个根。扫描仅访问已选目录和子目录，网页保存后触发一次，支持手动停止和重扫。未修改设备端应用、系统服务、路由器或防火墙。
- Windows amd64、PowerShell 7.7、Go 1.26.12、Node 24.13、Playwright 1.62.1、LLVM-MinGW。首次编译因 library.go 仍引用 sql.DB 而缺少 database/sql 导入失败，恢复后定向回归 8 项通过。server 下执行 `gofmt -l .`、`node --check`（admin.js、monitor.js、verify-admin.cjs）、`go vet ./...`、`go mod verify`、`pwsh -NoProfile -File .\verify.ps1` 均通过。启用 CGO、`LITEPLAY_BROWSER_TEST=1`，执行 `go test -p 2 -race -count=1 -v ./...`，29 项通过，无竞态报告，普通符号链接因权限跳过 1 项。另用 `LITEPLAY_ADMIN_WEBKIT=1 go test -count=1 -run TestAdminBrowser -v .` 验证 WebKit 通过。Chrome 与 Windows WebKit 均覆盖多目录选择、扫描、刷新、移除、取消、实际取流和窄屏布局。
- 设 `CGO_ENABLED=0 GOPROXY=off` 执行 `go build -trimpath`（windows/amd64、darwin/amd64、linux/arm64、linux/amd64）、`go test -c -trimpath`（linux/arm64、linux/amd64）、`go vet ./...`（linux/arm64、darwin/amd64）和 `go version -m` 均通过。WSL Ubuntu x86_64 执行 `./linux.test -test.v`，30 项通过。缺 FFmpeg 跳过 3 项，浏览器未启用跳过 2 项。WSL 仍提示 systemd 用户会话启动失败，未验证开机启动。
- 新包 `%LOCALAPPDATA%\LitePlay\LitePlay-M9-Pi4-arm64.tar.gz` 大小 36,242,452 字节，SHA-256 为 `67c85d96fb6afbc27763895f139e668aa9043065d1844e244cc77d73b56b3029`。Python 核验上版归档后仅复用合成样本，检查 ARM64 ELF、内嵌页面、执行权限及校验清单。WSL 临时目录执行 `python3 sm9.py`，`sha256sum -c SHA256SUMS` 通过，使用同源码 Linux amd64 服务验证空库、两个跨层级入口、统计数量与大小、重启、完整样片取流和停止共享。预览图和桌面程序在 `%LOCALAPPDATA%\LitePlay\M9`。
- 下一步按 [M9 验收](docs/TESTING.md) 在树莓派用临时样本库和手机、电视验证目录增删、实际播放、续播，再测 Wi-Fi、硬盘挂载与唤醒、USB 供电、SMART 和长时间运行。ARM64 实机未运行，未访问用户片源。

## 2026-12-26 · M9 单文件启动

- 新增 `deploy/linux/liteplay.sh` 和 `deploy/linux/build-launcher.py`。单文件内置 M9 Linux ARM64 程序，普通用户运行时校验、释放到个人目录、识别私网地址和已挂载 USB 分区、记住选择，启用 `-shared-only -volume-uuid -lan -control`，后台启动并显示一次性管理码。支持 status、admin、restart、stop 和 disk。未修改系统服务、网络配置、真实媒体盘或现有 M9 包。
- Windows amd64、PowerShell 7.7、Go 1.26.12、Python，执行 `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath`、`python deploy/linux/build-launcher.py`、`Get-FileHash`。发行文件 `%LOCALAPPDATA%\LitePlay\liteplay.sh`，11,714,010 字节，SHA-256 为 `79b1704fcb08dc8bde57d5682fd37fe3fffc7e4492dba9b4947c2a1236355b1b`。Python 解码后与已校验 M9 归档中的服务端逐字节一致。
- WSL Ubuntu x86_64、Python 3.12.3 执行临时 `python3 check.py`，包括 `bash -n liteplay.sh`、`bash liteplay.sh help`、LF 与内嵌校验。使用临时 HOME、模拟 ip、lsblk 和设备号，Go `go build -overlay` 构建仅绑定回环的 amd64 测试程序。验证无网提示、排除系统盘、带空格中文目录、后台启动、重新获取管理码、重复启动不新增进程、状态、重启、停止、错盘拒绝、多盘选择、过期 PID 和样本不变，全部通过。WSL 仍提示用户 systemd 会话启动失败，不影响本次测试。
- 下一步在 64 位树莓派上验证移动硬盘自动识别、手机登录和目录选择、关闭 SSH 后运行、重启后复用磁盘及停止命令。尚未在 ARM64 硬件或真实 USB 设备上运行脚本。

## 2026-12-26 · M9 可选 Samba 共享

- 发布独立的 `%LOCALAPPDATA%\LitePlay\setup-samba.sh`，15,329 字节，SHA-256 为 `9ec543cad5dc348af8caf4974dee085048bd493ba671cac4c32f7f6e7e006474`。原启动脚本校验值未变。首次配置要求原 USB NTFS3 分区已只读挂载在 `/mnt/liteplay-media`。按 UUID 记住目标，操作前要求终端确认，安装 Samba 须另行输入 INSTALL。专用账户使用独立密码，仅共享 Media，要求加密与家庭网段。为播放器保留原路径的只读绑定挂载。提供 status、password、stop。脚本不修改 fstab、系统服务单元、防火墙和路由器。
- Windows amd64、PowerShell 7.7、WSL Ubuntu 24.04 x86_64、Python 3.12.3。执行 `bash -n deploy/linux/setup-samba.sh` 和 `python3 -I deploy/linux/test-samba.py -v`，7 项通过。使用临时目录模拟挂载忙、拒绝写入、只读恢复、重复运行、链接拒绝、配置冲突与首启后错盘处理。未执行特权操作。
- WSL 提示 systemd 用户会话失败。测试辅助脚本初次因换行符失败，换为 LF。Ubuntu 更新源缓存版本下载返回 404，改用 apt-cache 列出的 noble 仓库原始版本，执行 `apt-get download` 和 `dpkg-deb --extract`，未安装软件包。独立检查首次因 WSL 临时目录或系统 Samba 运行目录缺失失败，改为在同一会话内使用临时 state、cache、lock、pid 目录。使用实际 `testparm 4.19.5` 和临时 Ubuntu 默认配置验证生成的 Media 段、账号、路径、读写、拒绝访客、网段、加密、备份和重复运行均通过。
- 下一步在树莓派实际确认 Samba 软件安装、NTFS3 双挂载权限、终端密码设置、Windows 认证复制小样本及 LitePlay 播放、重启后恢复和停止共享。未连接或修改真实树莓派及硬盘，未验证实机读写。

## 2026-12-26 · M10 指定媒体盘整盘版

- 服务端新增 `-whole-volume`，要求卷 UUID，与 `-shared-only` 互斥。本次启动按整盘范围展示根视频与全部子目录，保留原 SQLite 目录选择、配对和进度。后台自动扫描一次，允许停止和重扫。排除常见回收站、系统元数据目录、链接和其他设备挂载。管理页隐藏目录选择，旧选择 API 拒绝修改。未修改客户端或硬盘挂载策略。
- 使用 `python deploy/linux/build-launcher.py` 和 `--whole-uuid`、`--samba-output` 在项目外生成东芝盘专用版本。开发机 `%LOCALAPPDATA%\LitePlay\M10\liteplay.sh` 11,719,989 字节，SHA-256 为 `4c4f561ddb3c529680bf173d31eeaccc6530fb34592a0efa10193fda86c2a9d1`。`setup-samba.sh` 15,951 字节，SHA-256 为 `8aa66e535805e95855106eb688fd9e437e85ccc9ec596d907f95c9a9634b82a5`。Samba 需输入 WHOLE 明确授权后，Media 共享才改为根路径，允许专用账户读写及删除。原版独立保留。
- Windows amd64、Go 1.26.12、PowerShell 7.7、LLVM-MinGW、Playwright Chrome。执行 `go test -p 2 -race -count=1 -v ./...`，30 项通过，Windows 普通符号链接权限不足跳过 1 项。新增整盘浏览器用例后运行 `go test -run "TestWholeVolume|TestAdminBrowser" -count=1 -v .`，3 项通过，含登录、自动统计、隐藏选择按钮、重扫和 390 像素宽页面。执行 `gofmt -l .`、`node --check`、`go vet ./...`、`go mod verify`、`pwsh -NoProfile -File .\verify.ps1` 通过。Linux arm64 交叉构建、vet 和 `go version -m` 通过。
- WSL Ubuntu x86_64 执行 `./linux.test -test.v`，31 项通过，FFmpeg 缺失跳过 3 项，浏览器未启用跳过 3 项。初次并行验证出现临时服务启动和软件包清单失败，单独重试发现 restart 调用缺少参数，修复并重新打包。临时 `python3 check.py` 使用回环地址、临时库和模拟设备，验证两份脚本语法、ARM64 内嵌文件一致性、启动扫描、实际管理 API、根视频和嵌套目录、回收站排除、错盘拒绝、重启和停止。WSL 仍提示用户 systemd 会话失败。
- `python3 -I deploy/linux/test-samba.py -v` 8 项通过。临时提取的 Ubuntu Samba 4.19.5 `testparm` 验证旧共享切换整盘、重复配置、专用账号、禁访客与加密通过。未操作用户硬盘、系统服务或网络。下一步实机确认 ARM64 服务重启、原进度和配对、扫描耗时、Windows 断开旧连接后重连、实际 NTFS3 权限及取流。

## 2026-12-26 · M11 通用选盘与亮色界面

### 交付

- 启动器和 Samba 打包均已移除编译时的硬盘 UUID。普通用户启动时识别已挂载的 USB 数据分区，单盘自动选，多盘按编号选择。首次成功启动后将 UUID、挂载点和 scan_mode 存入本机 `~/.config/liteplay/config.json`，文件权限 0600。默认 full，手动改为 selected 可恢复目录选择。不自动挂载，缺盘拒绝切换，停服后使用 disk 选盘。旧 disk.json 在原卷原路径沿用原库，新卷通过 `-volume-library` 独立保存索引、授权和进度。Samba 独立核对 NTFS3 目标，增加 media 与 disk 操作，整盘可写要求单独确认。
- 管理中心、网页播放器和 Flutter 采用统一亮色，更新品牌、主机插画、状态卡、配对表单、续播卡片、焦点与播放控件。客户端 0.6.0+9。测试渲染和浏览器预览在电脑用户目录的 `tmp/LitePlay-M11-preview`。
- 电脑用户目录 `tmp/LitePlay-M11` 和 Android 的 `Download/LitePlay-M11` 包含 Linux ARM64 单文件 liteplay.sh、setup-samba.sh、LitePlay-0.6.0-android.apk、README.txt 和 SHA256SUMS。执行 `adb push` 后逐个用 `adb shell sha256sum` 与 `Get-FileHash` 比对，5 个文件一致。未安装 APK，未操作树莓派、实际媒体盘、路由器或系统服务。

### 实际验证

- Windows amd64、PowerShell 7.7、Go 1.26.12、LLVM-MinGW、Playwright 1.62.1。启用 LITEPLAY_BROWSER_TEST 后运行 `go test -p 2 -race -count=1 -v ./...`，32 项通过，Windows 符号链接权限不足跳过 1 项。运行 `go vet ./...`、`go mod verify`、`pwsh -NoProfile -File .\verify.ps1`、`node verify-web.cjs`、`git diff --check` 通过。Chrome 复测配对及 320/390/820 宽度、同路径换盘隔离通过。WebKit 首次与 WSL 并行出现超时，独立重跑 TestAdminBrowser 和 TestWholeVolumeBrowser 均通过。
- `CGO_ENABLED=0 go build -trimpath` 及 vet 完成 Linux arm64 和 Darwin amd64 交叉验证。用 `python deploy/linux/build-launcher.py <程序> <输出> --samba-output <共享脚本>` 打包。Ubuntu WSL amd64 执行 `./linux.test -test.v`，32 项通过，FFmpeg 缺失及未启用浏览器各跳过 3 项。WSL 提示用户 systemd 会话启动失败，测试命令正常退出。
- Windows Python 缺少 fcntl，改用 WSL Python 3.12.3 执行 `python3 -I deploy/linux/test-samba.py -v`，修正 Bash 入口未接收 media 和 disk 后 9 项通过。临时 `python3 check.py` 在回环地址、临时数据和模拟块设备上验证启动、状态、停止、旧配置迁移、换盘、错盘拒绝、重启预检、目录模式、文件权限及源文件不变。验证发行脚本 LF、bash -n、ARM64 内嵌程序及摘要一致。测试替身未用于发行。
- Flutter 3.50.4、Dart 3.14.4、JDK 17、Android SDK 36。新增的 320 像素深色系统偏好测试首次发现配对标题溢出 28 像素，调整标题自适应后 `flutter analyze --no-pub`、`flutter test --no-pub -r expanded` 通过，27 项通过。用临时 Flutter 测试和模拟数据渲染配对及媒体库页面。`pwsh -NoProfile -File .\build-android.ps1` 重打包，aapt、apksigner 和两种 ARM 架构产物核对通过，签名与上版一致。Gradle 报告弃用提示，包仅面向 ARM。

### 实机待测和下一步

在原挂载点升级 64 位树莓派，确认原配对、续播、整盘扫描及 NTFS3 权限。安装后验证 Android 真机与电视遥控、亮屏、横竖屏播放及 Wi-Fi 取流，按需验证 Samba 传输。Mac 原生客户端和 iPad Safari 仍待实测。

## 2026-12-26 · M11 Samba 首次运行修复

- 用户截图中首次创建管理目录后调用了不存在的 `Path.chown()`，尚未进入挂载或配置 Samba 的步骤。改用 `os.chown(path, 0, gid, follow_symlinks=False)`，保留已有目录类型、权限与属主校验。
- WSL Ubuntu、Python 3.12.3。原有测试模拟了目录函数，新增两项测试在旧版均复现第 46 行 AttributeError。修复后首次复测遇到临时目录缺失，改用独立的 `TMPDIR=$(mktemp -d)`，以 WSL root 执行 `bash -n deploy/linux/setup-samba.sh` 和 `python3 -I deploy/linux/test-samba.py -v`，11 项全部通过。真实创建临时目录并设置属主、属组、权限，验证中断重试、链接拒绝和授权失败，挂载与系统命令仍为模拟。WSL 启动曾提示 systemd 用户会话失败。
- 仅更新电脑 `tmp/LitePlay-M11` 与手机 `Download/LitePlay-M11` 的 setup-samba.sh 和 SHA256SUMS。脚本 16,457 字节，SHA-256 为 `6394cadd88fee35f931a90f17eec78c0d8927dd382796321891add87c73b8405`。用 adb push 同步后，对两端 5 个文件重新校验，全部一致。下一步在树莓派覆盖脚本并用普通用户执行 `bash ~/setup-samba.sh`，实际 NTFS3 挂载及 Samba 读写仍待验证。

## 2026-12-27 · M11 专用媒体盘 EXT4 迁移

- 用户实机日志显示已建 Samba 账户，原 NTFS 卷有 dirty 标记，驱动拒绝写挂载。用户明确不需要旧数据，要求提供复制到树莓派的 EXT4 脚本。新增独立 `format-disk.sh`，只接受 Samba 已登记的单分区 USB NTFS 盘。支持只预检，要求交互核对，卸载前后再次校验。创建新 UUID 并验证只读入口，然后调用 Samba 换绑和播放器选盘。独立启动和共享脚本不含格式化操作。
- `setup-samba.sh` 支持 NTFS3 和 EXT4。后者要求正确属主和属组，设置组继承和新建文件权限。原播放器脚本不用更换。已交付电脑用户目录 `tmp/LitePlay-EXT4` 及手机 `Download/LitePlay-EXT4`。运行 `adb push`，两份脚本、说明和校验清单逐个用 `adb shell sha256sum`、`Get-FileHash` 核对一致。
- Windows PowerShell、WSL Ubuntu x86_64、Python 3.12.3、e2fsprogs 1.47.0。临时普通文件试验发现 mkfs 不接受 root_perms，改用 root_owner 和挂载后按目录句柄设置权限。分别执行 `bash -n format-disk.sh`、`bash -n setup-samba.sh`、`python3 -I test-samba.py -v`（14 项通过）、`python3 -I test-format.py -v`（6 项通过）。对 64 MiB 临时文件实际执行 mkfs.ext4，blkid 和 debugfs 核对文件系统、卷标、UUID、属主和属组。模拟块设备和挂载，验证取消、错盘、换盘、已格式化拒绝、挂载验证失败等。WSL 提示用户 systemd 会话启动失败，测试退出码 0。
- 未对实盘执行操作，未更改系统服务。下一步在树莓派预检登记的分区，用户确认清空后再初始化，实机核对 Samba 写入、多层目录的读取、只读入口、重新配对及重启恢复。

## 2026-12-27 · M12 单文件启动和共享恢复

- 在已配置 Samba 和播放器的机器上只需替换发行版 liteplay.sh，首次 `bash ~/liteplay.sh setup` 选 1，日后 `bash ~/liteplay.sh`。保留仅播放器模式。恢复挂载时由 sudo 验证，核对已有账户、UUID、共享配置及家庭网段。拒绝错盘、变化的配置和已停用的挂载，不自动安装或启停系统服务。设置菜单另有明确授权的首次共享配置。发行包不含格式化脚本。
- Windows amd64、PowerShell 7、Go 1.26.12。执行 `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath` 和 `python deploy/linux/build-launcher.py`。本次 ARM64 程序哈希与 M11 相同。发行文件 11,749,208 字节，在电脑用户目录 `tmp/LitePlay-M12/liteplay.sh`，经 adb push 同步到手机 `Download/LitePlay-M12/liteplay.sh`，两端 SHA-256 均为 `2d7618b63c766fafdb8270317108f9f6635c4d27baffafc9cbf2e7a873d8e051`。
- WSL Ubuntu x86_64、Python 3.12.3。运行 `bash -n`、`python3 -I deploy/linux/test-samba.py -v`，17 项通过。临时 `python3 check.py` 验证包内程序和 Samba 源码、无格式化入口、运行中启用联动不换进程、模拟重启恢复、恢复失败不启动、关闭联动、仅共享 Media、停止共享、旧配置迁移、错盘拒绝和换盘。通过模拟硬盘和提权入口、真实回环服务与临时库运行。WSL 提示 root 的 systemd 用户会话启动失败，测试退出码 0。未修改树莓派或实际共享。
- 下一步在 64 位树莓派验证原有共享启动、sudo 交互、重启挂载、Windows 传输和只读播放。保留手动启动，未配置开机自启。

## 2026-12-27 · M13 一次安装和网页管理

- 发行版 `install-liteplay.sh` 由原普通用户执行，明确输入 INSTALL 后启用 liteplay-host.service。只接替身份匹配的旧进程，按原配置核对 USB 卷、共享账户和网段。缺少 Samba 时安装系统包。管理和播放为两个普通用户进程。HTTPS 8443 首次设置密码，支持选盘、卸载、整盘或目录模式、共享范围与密码、配对、重启播放、签名升级和程序回退。HTTP 8080 播放仍需配对，常驻版局域网管理入口跳转 HTTPS。无格式化入口，不改防火墙或路由器。本次未在用户树莓派上执行安装或修改系统服务。
- Windows amd64、PowerShell 7、Go 1.26.12，启用 `LITEPLAY_BROWSER_TEST=1`，运行 `go test -p 2 -race -count=1 -v ./...`、`go vet ./...`、`pwsh -NoProfile -File .\verify.ps1`、`go mod verify`。最后一次 34 项通过，1 项因 Windows 符号链接权限跳过，Linux 单独补测通过。中间一次与 WSL 并行运行有 1 项失败，截断摘要未记录具体用例，保留详细日志的单独重跑未复现。Chrome 自签名测试证书产生预期握手提示。已验证首次改密、原设备页往返、注销与窄屏布局，预览在用户目录 `tmp/LitePlay-M13-preview`，为临时数据。
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w"` 及 amd64 构建，`python deploy/linux/build-appliance.py <arm64程序> <临时发行目录> 1301`，Ed25519 密钥存于项目外。首装仅交付 sh，版本 1301 的同版 lpu 用于验签测试。电脑用户目录 `tmp/LitePlay-M13/install-liteplay.sh` 与 adb push 后手机 `Download/LitePlay-M13/install-liteplay.sh` 均为 8,211,059 字节，SHA-256 均为 `3fd1d34119e9e2a1a36225eb80dbce5dca16b5076eb393230ad82913afa50864`。
- WSL Ubuntu x86_64、Python 3.12.3、OpenSSL 3.0.13。对发行文件执行 `bash -n`，对临时 0644 单元执行 `systemd-analyze verify`。在 deploy/linux 运行 `python3 -I -B test-samba.py` 17 项、`LITEPLAY_DIST=<临时发行目录> python3 -I -B test-host.py -v` 6 项通过。含模拟安装与迁移、错盘和重复卷拒绝、挂载与共享范围切换、密码、签名篡改拒绝和试启动失败回退。首次模拟未补齐只读视图，完善模拟后通过。复查时修复整盘模式可能误用 Media 目录的问题并增加真实目标路径断言。WSL 曾提示 root 用户 systemd 会话失败，最终测试命令退出码 0。
- Linux amd64 `go test -c` 运行 TestSymlinkEscape、TestHostBoundary 通过。以 `unshare --net` 创建仅含回环网卡的临时网络，分配测试地址 192.168.38.19/24 后运行 `python3 -I -B test-host-net.py <amd64程序>`，通过真实普通用户进程、TLS、管理通道、旧入口跳转、HTTP 管理拒绝、配对及注销联调。磁盘、Samba、软件安装、systemd 启动均未对真实主机执行。
- 下一步在 64 位树莓派实测 M12 迁移与配对保留、断电后 Wi-Fi 和慢启动盘恢复、无盘启动、Windows SMB 写入、只读播放、升级与回退。管理网段变化、忘记密码、系统和文件系统异常仍需本地维护。

## 2026-12-27 · M14 可选远程播放，版本 1401

- Go 中转程序、树莓派端反向连接和 HTTPS 管理设置、Flutter 0.7.0+10 已交付。默认不开启。树莓派和中转之间校验证书与绑定凭据，手机只信任从家庭网络同步的树莓派证书。远程端只处理已配对设备的目录、继续观看、进度和原画请求，未转发免配对入口、首次配对、网页管理或 Samba。原生引擎通过手机上随机的回环地址读流。家庭网络优先，切换网络后可能需刷新或重新打开视频。仅限单路播放，默认每月 10 GB 远程响应体配额，不是运营商计费硬限额。
- 经用户授权，通过本机 SSH 别名在 Ubuntu 26.04 x86_64 测试机的独立目录运行单个低权限进程，仅监听 TCP 7099。限制单 CPU、96 MiB Go 内存软目标、128 个文件描述符和约 20 Mbit/s 应用层转发总速率。不依赖 Docker，没有操作现有服务、路由器、防火墙、安全组或注册系统服务。复查进程运行超过两小时，主机重启后需手动启动。凭据和密钥在项目外，不打进 APK、升级包或手机公共目录。
- 网络验证。SSH 只读 `ss` 确认 7099 原先无监听，部署后监听所有 IPv4 接口。服务器本机 TLS 1.3 证书核验通过。经仅绑定电脑回环的临时 SSH 转发运行 `go test -count=1 -v ./internal/relay`，错误凭据拒绝、内层 TLS 和 128 KiB 合成数据一致性通过，临时转发已结束。直接从 Windows 连接公网地址复测两轮，TestBridge 均在建立源端连接时失败。手机 adb 发起的 7099 测试也超时。服务器 UFW 未启用，IPv4 INPUT 默认 ACCEPT。未确认拦截点，不能据此判定公网已通。
- Windows amd64、PowerShell 7、Go 1.26.12、Chrome。启用 `LITEPLAY_BROWSER_TEST=1` 与 `LITEPLAY_RELAY_DART=1` 运行 `go test -p 1 -race -count=1 -v ./...`，37 项通过，Windows 缺符号链接权限跳过 1 项，Linux 已补测。运行 `go vet ./...`、`pwsh -NoProfile -File .\verify.ps1`、`go mod verify` 成功。管理页绑定、保存、刷新与关闭，临时库 Dart 客户端证书校验、外网地址回退、HEAD、三次 Range 跳读、进度写入、设备撤销、额度和单路切换通过。未传输真实片源。
- Flutter 首次分析发现两处缺大括号，修正后 `flutter analyze --no-pub`、`flutter test --no-pub -r expanded` 通过 27 项。执行 `pwsh -NoProfile -File .\build-android.ps1`，Gradle 有弃用提示。apksigner 签名与旧 0.6.0 包一致，aapt 确认 0.7.0+10，包含 arm64-v8a 和 armeabi-v7a。没有安装到手机或树莓派。
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w"` 和 amd64 交叉构建，`python deploy/linux/build-appliance.py <ARM64程序> <临时目录> 1401`。使用已交付 M13 安装器内公钥验签成功，首次安装器和升级包有效载荷一致。WSL Ubuntu x86_64 在临时目录执行 `bash -n`、`systemd-analyze verify`、`python3 -I -B test-samba.py` 17 项、`LITEPLAY_DIST=<发行目录> python3 -I -B test-host.py -v` 6 项、Linux 测试二进制 4 项及隔离网络 `test-host-net.py` 均通过。WSL 仍有 root 用户 systemd 会话启动提示。
- 已在用户目录 `tmp/LitePlay-M14` 和手机 `Download/LitePlay-M14` 放置签名升级包、新装脚本、APK、说明和校验清单，adb push 后逐一核对 SHA-256，5 个文件一致。升级包 SHA-256 为 `f5453995f30e2e2a57e070e30a5894f050cbf03c1e4a21901cb0e56d7890e4b4`。
- 下一步由有权限的网络管理员核对公网地址映射、云安全组 TCP 7099 入站及来源限制。确认允许实际视频流量后，实测树莓派更新、家庭证书同步、手机移动网络及已有 VPN 下的访问、长时间播放和拖动。不能以 SSH 或本机联调代替公网验收。

## 2026-12-27 · M14 版本 1402 · 迁移中转并修复证书兼容性

- 原服务器的 TCP 8081 已被其他进程占用，未更改。按用户指示迁移到新 Ubuntu 20.04.6 x86_64 主机，先核对 TCP 7099 空闲、程序目录与独立 UID，再运行 `python3 -I -B /opt/liteplay-relay/start-relay.py`。使用独立低权限进程，新建中转凭据。未动 Docker、系统服务、防火墙、安全组或其他业务。未配置开机启动。确认公网传输通过后，按 PID、进程身份、二进制哈希和监听信息确认旧中转无活动连接，使用 pidfd 仅停止旧进程，旧机 7099 已无监听，文件和旧凭据留作备份。
- Windows PowerShell 7、Go 1.26.12。设置 `LITEPLAY_TEST_LINK` 指向新私有绑定，关闭回环替代，`go test -count=1 -v ./internal/relay` 从公网通过错误凭据拒绝和 128 KiB 合成数据验证。手机 nc 未取得有效握手，改用手机自带 curl 和临时公钥证书。首次出现 curl 60，提示无法读取 X.509 签发者。给新证书设置非空签发者并替换旧的空签发者播放证书，保留 IP SAN 和完整 TLS 验证。
- 通过 `go test -overlay <临时覆盖文件> -count=1 -run '^TestRemotePlayback$' -v .` 用 Windows 临时媒体库模拟树莓派，连接真实中转。Dart 客户端完成目录、读流和跳读验证。Android 真机通过 adb 调用系统 curl 走公网 TCP 7099，读取 bytes=2-5 返回 206 和 2345，访问管理页返回 403，设备撤销后读流返回 401。使用临时配对、合成数据和临时证书，未上传用户片源。清除外部测试绑定环境变量后 `go test -race -count=1 -run '^Test(Remote|Bridge)' -v ./...` 4 项通过，`go vet ./...` 通过。
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w"` 和 `python deploy/linux/build-appliance.py <ARM64程序> <临时目录> 1402`。使用 M13、1401 的公钥验证签名，核对首次安装器和升级包内容一致。电脑用户目录 `tmp/LitePlay-M14-1402` 和手机 `Download/LitePlay-M14-1402` 的 4 个文件 SHA-256 一致。升级包 SHA-256 为 `de632a6b0bde46754eb7a44d108e40b0635db9d25591d8b134d04df76d534582`。Android 继续使用 0.7.0。电脑原私密绑定文件已更新，未发到公共下载目录。
- 还需在树莓派网页升级、重新导入最新绑定，在家庭 Wi-Fi 下同步 App 证书，实测移动网络和已有 VPN 下的真实播放、拖动和长时间稳定性。公网合成数据验证不能替代实机播放。

### 2026-12-27 · 1402 完整安装套件

- Windows amd64、PowerShell 7，重新执行 `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go -C server build -p 1 -trimpath -ldflags="-s -w"`、`python deploy/linux/build-appliance.py <ARM64程序> <临时目录> 1402` 和 `pwsh -NoProfile -File client/build-android.ps1`。Git Bash 的 `bash -n` 检查通过。Python 验证安装脚本内签名、架构和版本，内嵌内容与已发的 1402 升级包完全一致。新装无需再升级，已有 M13 或 1401 使用网页上传同一份 1402 升级包。
- Android SDK 36 的 `apksigner verify --print-certs` 和 `aapt dump badging` 确认 APK 签名与原版匹配，版本 0.7.0+10，支持 arm64-v8a、armeabi-v7a。安装器及 APK 与之前交付的同版本文件哈希一致。已通过 `adb push` 将安装器、APK、说明从电脑用户目录 `tmp/LitePlay-1402-Full` 同步到手机 `Download/LitePlay-1402-Full`，三个文件的 SHA-256 全部一致。私密绑定文件保留在电脑。无构建失败，Gradle 有弃用提示。本次只打包和同步，未覆盖设备安装，实机待测项同上。

## 2026-12-27 · M15 版本 1501 · 统一后台及远程播放排查

- 常驻版 HTTPS 8443 的 `/admin` 和 `/admin/` 重定向至根页面。主机和播放器使用同一套管理页面，共用独立版媒体组件。桌面侧栏、手机底栏、系统分组、登录和密码设置、硬盘、扫描、配对、共享、远程播放和签名升级均已整合。播放进程离线时仍可操作主机。手动运行版的独立管理入口保留。
- 管理员手动触发中转回环测速，固定连接已绑定的 7099，验证本机播放证书，单次授权、15 秒间隔、最多 4 MiB 合成数据，计入月度额度，遇远程传输让行。显示首字节、吞吐、码率估算、5 秒远程发送均值和 30 秒取流及替换计数。未连生产中转、未读取用户影片，未更改云端、Docker、系统服务或 Android。手机网络、VPN 和真实硬盘不在本次测速路径内。
- Windows amd64、PowerShell 7、Go 1.26.12、Chrome / Playwright、Dart。清除临时外部绑定环境变量，启用 `LITEPLAY_BROWSER_TEST=1` 和 `LITEPLAY_RELAY_DART=1`，在 server 执行 `go test -p 1 -race -count=1 -v ./...` 最终 39 通过、1 跳过（Windows 无符号链接权限，Linux 补测通过）。`go vet ./...`、`pwsh -NoProfile -File ./verify.ps1`、`go mod verify` 通过。浏览器覆盖 1280、768、375、320 像素宽，含旧入口、登录、扫描、配对码、远程设置、模拟测速结果、播放服务离线与退出。初测离线用例误等隐藏概览，已改为等待离线提示。首次回归失败源于速率浮点精确比较，改为核对实际计量后通过。Windows 回环中转 18.11 Mbps，首字节 8 ms。
- WSL Ubuntu amd64 临时目录运行 `python3 -I -B test-samba.py` 17 项、`LITEPLAY_DIST=<临时发行目录> python3 -I -B test-host.py -v` 6 项、`systemd-analyze verify`、`bash -n`、Go Linux 测试二进制 5 项和隔离网络 `unshare --net` 内的 `test-host-net.py` 全部通过。覆盖模拟挂载、签名篡改、试启动失败、回退、真实 HTTPS 管理和临时播放进程。WSL 提示 root 用户的 systemd 会话未启动，未影响独立测试。Linux 回环中转 17.81 Mbps，首字节 3 ms。
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go -C server build -p 1 -trimpath -ldflags="-s -w"` 和 `python deploy/linux/build-appliance.py <ARM64程序> <临时目录> 1501`，用 M13 和 1402 安装器公钥验签，确认启动器相同、签名内容与本次新安装器一致，核对架构与内嵌资源。仅将 `LitePlay-1501.lpu` 放入用户目录 `tmp/LitePlay-M15`，通过 `adb push` 同步到手机 `Download/LitePlay-M15`，两端 SHA-256 同为 `c7f31a750071f18a2cb8819255df4173a6293aa48874853a3345d87b206245dd`。
- 下一步在树莓派原管理页安装升级包，真机确认挂载、配对和进度保留。在不同时间测家庭上行和中转，比较同一影片在家、蜂窝和外部 Wi-Fi 的表现，检查 VPN 路由、云端出网限速、低码率副本和连续播放下的请求替换。未用本机回环结果推断公网实测速率，未判定卡顿根因。

## 2026-12-27 · M15 中转解除 20 Mbps 限速与 1502 网页修正

- 用户截图确认 1501 管理页可用。此前中转测速 0.38 Mbps，首字节 1073 ms，4 MiB 仅接收 0.36 MiB。播放期间另一次截图为 8.78 Mbps、30 秒 14 次请求和 12 次替换。更新前通过 `ss -ntiH` 仅采样 TCP 7099，不读取内容，看到中转接收速率有约 0.2 至 8 Mbps 的短时波动。连接换代影响采样，未证明丢包、上行带宽或播放器是唯一原因。
- 按用户确认去掉公网中转共享速率调度，保留双向超时、固定缓冲、并发、配对、流量额度和单路播放约束。LitePlay 专用启动脚本的端口检查启用 SO_REUSEADDR，验证仍拒绝重复监听。Windows amd64、PowerShell 7、Go 1.26.12，启用 Chrome 和 Dart 本地测试并清空外部测试绑定，`go test -p 1 -race -count=1 -v -run '^Test(Bridge|HostBrowser|ProbeGuards|Remote.*)$' ./...` 6 项通过，`go vet ./...` 通过。合成回环测试超过 20 Mbps，不代表公网速度。
- `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go -C server build -p 1 -trimpath -ldflags="-s -w" -o <临时程序> ./cmd/liteplay-relay`。通过 `ssh prod` 和 `scp` 仅更新 LitePlay 中转二进制和启动脚本，核对原进程身份、哈希、端口和权限，用 pidfd 停止旧进程。原程序和启动脚本备份在中转目录的 `.rollout-FIWVFOmO/previous`。保留原凭据和低权限运行方式，未改 Docker、系统服务、防火墙或其他业务。约 1.23 秒后核对新进程、哈希和监听成功，恢复 4 条连接。公网 TLS 1.3 匿名请求返回预期 403。两轮采样未观察到持续视频流，待手机重开影片，复测不拖动时的速率和替换次数。
- 可选 1502 只修正管理页固定上限提示和码率估算。用 Linux ARM64 交叉构建及 `python deploy/linux/build-appliance.py <程序> <临时目录> 1502` 打包，M13 和 1402 公钥验签通过，`adb push` 后电脑 `tmp/LitePlay-M15` 与手机 `Download/LitePlay-M15` 的 `LitePlay-1502.lpu` SHA-256 均为 `a4070025347ebca03d67eb022500443f3028769a3b8d0b2a7bc5673e8aaf95f9`。未在树莓派安装，不影响线上限速解除。无本轮测试失败。

### M15 · 取消限速后手机连续播放复测

- 用户确认重新打开影片且没有拖动。Windows PowerShell 经 `ssh prod` 在 Ubuntu 上只读执行 `python3 -I -B /opt/liteplay-relay/start-relay.py status`、运行程序 SHA-256 核对和 `ss -ntipH state established '( sport = :7099 )'`，确认新版正在运行。仅统计 LitePlay 的 TCP 计数器，未抓取内容、保存地址、修改服务器或重启服务。两轮采样均成功。
- 首轮 60 秒每 0.5 秒采样，按两秒分组。中转接收约 0.78 Mbps，发送获确认约 0.70 Mbps，30 组里 26 组低于 1 Mbps。第 20 至 34 秒主要流连接未变，收发均约 0.1 Mbps。另测 25 秒每 0.25 秒采样，按流量方向识别主要连接，接收约 2.24 Mbps，发送获确认约 2.01 Mbps。家庭侧和手机侧的 TCP 平滑往返时间样本中位数分别约 219 和 41 ms，手机侧发送队列中位数为 0。两次都出现多条短连接。采样可能漏掉短连接和连接关闭前的字节，不能用收发差计算丢包率，也不能直接把连接数当作 HTTP 请求替换数。
- 建议用同一影片、相同手机网络，树莓派改有线后比较。若仍慢，核对家庭宽带上行和到中转的路由，结合树莓派「远程原片传输」30 秒替换计数检查客户端取流。未确认具体瓶颈，未验证手机画面流畅度。

## 2026-12-27 · M16 远程播放优化 · 服务端 1601 与 Android 0.8.0+11

- 仅远程中转启用原片分段和额外预读。启动目标 4 秒，预读目标 45 秒，播放器前向上限 48 MiB。手机代理最多 8 MiB 片段，初始 256 KiB，顺序最大 2 MiB，按需复用、合并重叠读取。临时错误从缺失字节继续，每段最多额外 3 次。播放器控制层显示下载速度、前方缓冲时长与重试。服务端下发 ETag、拒绝同次播放过时的分段序号，远程连接空闲时间从 35 秒延长到 70 秒，保留鉴权、撤销、单设备、流量额度和旧客户端兼容性。
- Windows amd64 / PowerShell 7 / Go 1.26.12。清除外部测试绑定，`LITEPLAY_RELAY_DART=1` 下 `go test -p 1 -race -count=1 -v ./...` 36 项通过、5 项跳过。开启 `LITEPLAY_BROWSER_TEST=1` 后 `go test -count=1 -v -run Browser .` 通过 5 项（含原跳过的 4 项 Chrome 测试）。Windows 因权限跳过的符号链接测试在 Linux 通过。`go vet ./...`、`go mod verify`、`pwsh -NoProfile -File ./verify.ps1` 通过。
- Flutter / Dart，`flutter analyze --no-pub` 首轮提示括号及工具导入、插值风格，修正后通过。`flutter test --no-pub -r expanded` 28 项通过。`dart --packages=.dart_tool/package_config.json tool/buffer_check.dart` 初测模拟断线时响应头重复写入，修正测试夹具后 14 组通过，含暂停收包、半途断开、并行读取、拖动、授权失效和清理。约 12 MiB 合成数据的 7 段复用 1 条连接。临时目录内用 FFmpeg testsrc2 生成 14 秒 H.264 MP4，回环代理在第二段传输 64 KiB 后主动断开。恢复后从头及跳转 7.5 秒解码，`ffmpeg -f hash -hash sha256` 均与直接解码一致。
- WSL Ubuntu amd64，`python3 -I -B test-samba.py` 17 项、`LITEPLAY_DIST=<临时目录> python3 -I -B test-host.py -v` 6 项、Linux Go 测试 6 项、隔离网络 `unshare --net` 中的 `test-host-net.py` 通过，含签名、回退和旧请求保护。WSL 报告 root 的 systemd 用户会话启动失败，未影响独立测试。
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go -C server build -p 1 -trimpath -ldflags="-s -w"` 与 `python deploy/linux/build-appliance.py <ARM64程序> <临时发行目录> 1601`，M13 和 1402 公钥验签通过。执行 `pwsh -NoProfile -File client/build-android.ps1`。Android SDK 36 的 aapt 和 apksigner 确认版本 0.8.0+11、arm64-v8a 和 armeabi-v7a，签名与 M14 中留存的 0.7.0 相同。Gradle 有弃用提示。通过 `adb push` 将两个文件从用户目录 `tmp/LitePlay-M16` 同步至手机 `Download/LitePlay-M16`，两端 SHA-256 一致。
  - LitePlay-1601.lpu　`5cbe8359ee667fa73341f66b50c64bba13b3685f1379b822e60e88027d501e17`
  - LitePlay-0.8.0-android.apk　`6469376c44d676c86a2755b84741505dd54974905a4e9af0d7d056dc68523785`
- 本轮仅交付文件，未在树莓派或手机安装，未修改公网中转。下一步使用同一影片、现有 Wi-Fi、手机蜂窝和原 VPN 实测首帧、连续播放、拖动、重试及进度保存，观察实际缓冲秒数和请求替换次数。原片码率长期超过实际带宽时依然会卡。

### M16 升级后远程播放实测（2026-12-27）

- 用户报告已升级，手机远程播放期间未手动拖动。Windows PowerShell 经 `ssh prod` 在 Ubuntu 20.04 只读运行 `ss -ntipH state established '( sport = :7099 )'`，用 `python3 -I -B -` 汇总 LitePlay 中转计数，未修改服务或读取媒体。两轮均已解除 20 Mbps 限速。
- 与上次相同，60 秒每 0.5 秒采样，观察到新增 TCP 连接 267 条（上次 20 条，含两侧、备用和控制连接）。接收约 1.41 Mbps，发送获确认约 0.70 Mbps（上次 0.78 和 0.70）。另测 25 秒每 0.25 秒采样，按主要流量方向推测家庭侧与手机侧，平滑 RTT 中位数分别为 27 和 52 ms（上次 219 和 41 ms），手机侧发送队列中位数约 132 KiB（上次 0）。
- 另测 20 秒每 0.1 秒采样，推测手机侧的 60 条连接中有 57 条在窗口内出现并消失，观测时长中位数约 0.2 秒。30 秒内中转进程 `/proc/<pid>/io` 的 rchar/wchar 增量折合约 4.05/3.90 Mbps，含双向协议数据。短连接会使 ss 漏计字节，进程读写和 TCP 确认均无法直接反映可播放数据量。无法从加密中转确认 HTTP 取消原因及卡顿情况。
- 本地临时目录使用 `dart --packages=client/.dart_tool/package_config.json <临时目录>/check.dart`，复用 tool/buffer_check.dart 的 slow 场景，合成数据每 200 ms 发送 32 KiB。读取开头 1 KiB 后再读取偏移 64 或 192 KiB 处的 1 KiB，校验均通过，分别用了 1 和 2 条上游连接。下一步核对实机请求替换、缓冲秒数和客户端取消原因，验证是否有播放器探测触发重新连接。尚不能归因于客户端、Wi-Fi 或 VPN。

### M16 拖动后卡顿排查

- 用户反馈新视频从头流畅，拖动进度后卡顿。截图中中转回环 7.98 Mbps，首字节 157 ms，远程原片发送近 5 秒 6.71 Mbps，30 秒 95 次请求、0 次替换。按 server/remote.go 的 beginRead，替换仅统计服务端接收新请求时旧传输仍活跃的情况。无法从连接数推断客户端取消次数。手机滑块仅在松手后提交跳转，远程播放器配置了 4 秒缓冲目标。
- Windows x64 / Dart 3.14.4 / FFmpeg，在临时目录用 `ffmpeg -f lavfi -i testsrc2=size=960x540:rate=25` 生成 24 秒 4 Mbps H.264 MP4，`ffprobe -skip_frame nokey` 确认关键帧间隔。用 `dart --packages=<客户端 package_config.json> repeat.dart` 和 `short.dart` 通过现有 RemoteBuffer 回环读取，每个请求等 120 ms，每 32 KiB 延迟 32 ms。首轮连续跳转有缓存影响，复测每组重建代理、先解码开头一帧，再单独运行 `ffmpeg -ss <目标> -threads 1 -i <回环地址> -frames:v 1 -f hash -hash sha256 -`。10 秒关键帧间隔下，9.5 秒处耗时 6.67 秒，10.5 秒处 0.92 秒。改为 1 秒间隔后，9.5 秒处 0.95 秒。三组分别新增 2 次上游请求，帧哈希均匹配直接读取。另试 -noaccurate_seek 耗时 6.60 秒，此配置下未观察到加速。
- 以上计时包含 FFmpeg 进程启动和单帧解码，未模拟 Android 播放器缓冲策略。尚未获知实际影片关键帧间隔或手机恢复时长。下一步区分跳转后一次性等待与恢复后反复停顿，再对照手机缓冲、下载和重试。未改动播放代码、线上服务或用户媒体。

## 2026-12-27 · M17 远程跳转后连续缓冲 · Android 0.8.1+12

- 用户反馈跳转后反复播放几秒又停顿。从头播放保持 4 秒缓冲目标，首次手动跳转后将重新缓冲目标设为 7 秒，保留原画和原定位方式。代理给前方 384 KiB 内的跳读最多 650 ms 等待预读追上，零散小请求减少多余预读，恢复顺序读取时扩大分段。跳转命中缓存也会淘汰旧长读取。远程控制栏增加本次请求、取消、首字节缓存命中和重试计数，不保存路径、令牌或观看记录。未修改服务端和中转。
- Windows x64 / PowerShell 7 / Dart 3.14.4。在 client 运行 `dart --packages=.dart_tool/package_config.json tool/buffer_check.dart`。模拟起播后跳至 4 MiB，再间隔 192 KiB 读 16 个 4 KiB 范围。原版触发重连断言，完整场景含起播共 17 条连接，探测段 2579 ms。第一版 2 条连接但多下载了跳过的内容，用时 2857 ms。缩小零散读取预读量后两次分别为 1431、1438 ms，含起播 16 次上游请求、2 条连接。继续顺序读取 1 MiB 仅新增 1 次请求。最终 17 组全部通过，含附近下载停滞、跳回缓存、断线恢复和授权失败。此为合成访问模式，尚不确定实机出现相同读法。
- `flutter analyze --no-pub` 无问题，`flutter test --no-pub -r expanded` 28 项通过。临时目录用 FFmpeg testsrc2 合成 24 秒 H.264 MP4，Dart 回环代理经 RemoteBuffer 模拟延迟，依次从 0、14.5、3.5、13.9、21.5 秒用 `ffmpeg -ss <位置> -threads 1 -i <地址> -frames:v 50 -f hash -hash sha256 -` 解码，均与直接读取帧哈希一致。
- `pwsh -NoProfile -File client/build-android.ps1` 成功，Gradle 仍有弃用提示。SDK 36 的 aapt、apksigner 确认版本 0.8.1+12、两种 ARM 架构及与 M16 相同的签名。使用 adb push 从用户目录 tmp/LitePlay-M17 同步到手机 Download/LitePlay-M17，LitePlay-0.8.1-android.apk 两端 SHA-256 均为 `22dedcb5452fe1aa29eb8d784f2823773fc9bd9b90ec10e010bc196e4cb6fca7`。未代装，未实测 Android 播放。下一步用相同影片和网络跳到原卡顿位置，观察 60 秒内缓冲是否反复归零及取消、重试变化。

## 2026-12-27 · M18 远程播放取消过多 · Android 0.8.2+13

- 用户反馈 0.8.1 在 Wi-Fi 下也卡顿。本次实测为蜂窝网络、已拖动。手机截图显示下载 1.15 Mbps，缓冲 1.7 秒，累计请求 546，主动取消 1524，首字节命中 1509/1526，重试 0。取消发生在客户端，可能早于实际发出 HTTP 请求。无法由此推断蜂窝丢包或复现家里直连表现。
- Windows PowerShell 经 `ssh prod` 只读运行 `ss -ntipH state established '( sport = :7099 )'`，用 `python3 -I -B -` 统计连接与中转进程 io。60 秒内约 40 秒后流量归零，原因未知。只比较两次开头 30 秒，每 0.5 秒采样，新增连接 144 条，上次 0.8.0 未拖动时为 140 条。进程 30 秒读写约 4.12/3.86 Mbps，上次 30 秒另测约 4.05/3.90 Mbps，均含协议开销。另测 20 秒每 0.1 秒采样，推测手机侧观察到 75 条连接（上次 60），完整落在窗口内的 73 条中位存续 0.2 秒（上次 0.2）。25 秒每 0.25 秒取样，按流量方向估计家庭和手机侧 TCP RTT 中位数约 27/47 ms（上次 27/52），本轮有效样本仅 14/6 个。未改动中转服务。加密中转无法测出可用视频字节比例。
- 本地复现两个已缓存位置交替打开长范围、仅读首段后断开。0.8.1 共 82 次读取、80 次首字节命中，仍有 78 次取消、83 次上游请求、79 条连接。仅移除自动抢占后仍有 19 至 20 次请求，说明需要检测播放器关闭连接。现在长响应由代理监听本地套接字断开，普通读取共用一个上游下载，手动跳转后 1.5 秒内仅第一条读取可抢占。撤回 7 秒缓冲调整，恢复 4 秒。相同模拟降到 0 次取消、2 次上游请求、1 条连接。增加到 1526 次读取仍为 2 次上游请求。该测试使用合成数据，无法得知实际播放器每次所读位置。
- Windows x64 / Dart 3.14.4。`dart --packages=.dart_tool/package_config.json tool/buffer_check.dart` 19 组通过。初版夹具返回类型错误，已修正。新增断开重读与并行长范围校验。`flutter analyze --no-pub`、`flutter test --no-pub -r expanded` 28 项、`LITEPLAY_RELAY_DART=1` 下 `go -C server test -p 1 -count=1 -v -run '^TestRemote(Playback|ReadOrder)$' .` 均通过。临时目录 FFmpeg 合成 24 秒 H.264，回环模拟延迟，0、14.5、3.5、13.9、21.5 秒起各解码 50 帧，`-f hash -hash sha256` 均匹配直接解码。该场景部分跳转耗时比上版长，未验证实机流畅性。
- `pwsh -NoProfile -File client/build-android.ps1` 成功，Gradle 有弃用提示。SDK 36 aapt、apksigner 确认 Android 0.8.2+13、双 ARM 架构、签名和 0.8.1 相同。已用 adb push 从用户目录 tmp/LitePlay-M18 同步到手机 Download/LitePlay-M18，LitePlay-0.8.2-android.apk 两端 SHA-256 均为 `86ff93cb133fa8d1a711965cada72ffff4d0de735cac104e77c06c3deb67d16c`。未安装。下一步实机分别验证外部 Wi-Fi、家庭直连和蜂窝网络，单次拖动后检查取消是否停止增长，缓冲能否保持及是否继续卡顿。

## 2026-12-28 · M19 家庭直连缓冲 · Android 0.8.3+14

- 用户确认 0.8.2 远程播放已恢复，家庭直连仍反复转圈。已同步远程配置的客户端在家庭 HTTPS 7099 直连时也复用同一端点的 HEAD 元数据、分段缓存、断线续传、主动跳转通知及播放器内存预读配置。播放栏按正在使用的视频端点显示「家庭直连」或「远程」，进度接口的路由变化不会改变该标识。保留远程下载算法和未同步配置的旧 HTTP 8080 路径。服务端仅新增测试。
- Windows x64 / PowerShell 7 / Go 1.26.12 / Dart 3.14.4。设置 `LITEPLAY_RELAY_DART=1`，新增 `TestDirectBufferedPlayback`。临时媒体和数据库、回环 TLS、实际 Go 播放处理器和 Dart 代理。读取两个 256 KiB 片段后，在两个位置交替进行 40 次只读开头的长请求。旧代码未通过，服务端记录 42 次视频 GET、60,620,800 字节写入。修改后 `go -C server test -p 1 -count=1 -v -run '^Test(DirectBufferedPlayback|RemotePlayback|RemoteReadOrder)$' .` 三项通过，局域网用例再单独跑 `-count=3` 均为 2 次 GET、524,288 字节。写入量为模拟场景的应用层计数，不能直接换算成实机 Wi-Fi 消耗。
- client 目录 `flutter analyze --no-pub` 无问题，`flutter test --no-pub -r expanded` 28 项通过，`dart --packages=.dart_tool/package_config.json tool/buffer_check.dart` 19 组通过。临时目录 FFmpeg 生成 24 秒 4 Mbps H.264 MP4，使用 `go -C server test -overlay <临时测试配置> -p 1 -count=1 -run '^TestDirectBufferedPlayback$' -v .` 经同一家庭 TLS 处理器和客户端代理测试 0、14.5、3.5、13.9、21.5 秒五处。每处 `ffmpeg -ss <位置> -threads 1 -i <地址> -frames:v 50 -f hash -hash sha256 -` 解码均匹配直接读取。
- `pwsh -NoProfile -File client/build-android.ps1` 成功，Gradle 仍有弃用提示。SDK 36 aapt 与 apksigner 确认版本 0.8.3+14、双 ARM 架构、签名与 0.8.2 一致。通过 adb push 从用户目录 tmp/LitePlay-M19 同步至手机 Download/LitePlay-M19。LitePlay-0.8.3-android.apk 两端 SHA-256 均为 `cd04077a0eab2c17d5bc0b2b26a03946233af58dc941d9a533158a0a468cb859`。未代装。下一步在家庭 Wi-Fi 下确认显示「家庭直连」，用同一影片验证起播、跳转后持续播放、缓冲时长和进度保存。

## 2026-12-28 · Windows 视频搬移设计交接（仅文档，尚未开发）

- 用户确认后续由其他 AI 实施，再独立核验。设计入口为 [MOVE_DESIGN.md](docs/MOVE_DESIGN.md)，配套 [MOVE_CONTRACT.md](docs/MOVE_CONTRACT.md) 与 [MOVE_ACCEPTANCE.md](docs/MOVE_ACCEPTANCE.md)。仍以 M19 为最近可运行版本。此记录不构成实施、部署或删除授权。
- Windows / PowerShell 7 通过 Get-Content 校对内部链接、表格列数和 63 个唯一用例编号，使用 Compress-Archive 生成用户 tmp 目录中的 LitePlay-Move-Design-v1.0.zip，ZipFile 与 Get-FileHash 核验三份文档逐项一致。不含代码、配置及附件。
- 未更改程序或线上服务，未测试搬移功能。下一步由实施者在获准后按阶段交付，复核时独立验证整批回执、目标保护、源文件身份、断电恢复与播放回归。云主机迁移和高危告警处置另行评估。

## 2026-12-28 · M20 阶段 A · 搬移基线与隔离夹具（仅测试基础设施，未改播放行为）

### 交付

- 核实基线：设计所述“大量本地修改”已归档于提交 `0bd9f77`，工作区干净。确认中转 broker 对客户端首字节 22（TLS handshake）与反向注册分流、内层 TLS 由树莓派终结，**搬移可复用现有中转且无需修改中转**；`/admin/api/[a-z-]+` 代理可承载 `move-*` 管理路径。决策记录见 [MOVE_DECISIONS.md](docs/MOVE_DECISIONS.md)。
- 新增 `server/internal/movetest`：隔离夹具（两个源目录、空目标卷、数据区、目录外哨兵）、确定性合成字节、流式独立 SHA-256、FFmpeg 可解码样本助手。新增 `server/internal/moveproto`：协议版本、错误码、冻结清单规范序列化与固定测试向量、`.lpmove` 绑定格式校验、严格解码。两者均为纯数据/夹具代码，不接入现有服务，播放行为零改动。
- 新增 `server/verify-loopback.py`：`verify.ps1` 的跨平台等价验收（本会话无 pwsh 7）。真实构建并启动进程，断言仅回环监听、206、重启 ID 与进度恢复、样本哈希不变，仅用系统临时目录。

### 实际验证（Windows 10 x64，PowerShell 5.1，Go 1.26.12，Node 22.23.4，Playwright 1.63.0 经 NODE_PATH，系统 Chrome，FFmpeg 9.0.1，Flutter 3.50.4 / Dart 3.14.4，LLVM-MinGW 20261215，WSL Ubuntu）

| 命令（server 或 client 下） | 结果 |
| --- | --- |
| `gofmt -l .`、`go vet ./...`、`go mod verify` | 通过，all modules verified |
| `go test -count=1 ./...` | 通过（含 movetest、moveproto） |
| `LITEPLAY_BROWSER_TEST=1 go test -count=1 -v ./...` | Chrome 面板、配对、会话、整盘浏览器用例通过；TestSymlinkEscape 因 Windows 权限跳过，TestDirectBufferedPlayback 未启用 Dart 跳过 |
| `LITEPLAY_RELAY_DART=1 go test -p 1 -run '^Test(DirectBufferedPlayback\|RemotePlayback\|RemoteReadOrder)$' .` | 3 项通过；家庭直连 2 次 GET、524288 字节，与 M19 一致；回环测速 2238.69 Mbps、首字节 2 ms |
| `python verify-loopback.py` | 通过：仅 127.0.0.1:8080、206 bytes 2-5/16、重启进度 1395000/3150000 ms 版本 1、样本哈希不变 |
| client：`dart pub get --enforce-lockfile --offline`、`flutter analyze --no-pub`、`flutter test --no-pub`、`tool/buffer_check.dart` | 依赖锁定成功、分析无问题、28 项通过、缓冲 19 组通过 |
| `CGO_ENABLED=1 CC=clang go test -p 2 -race -count=1 ./...` | 首次与跨平台构建/WSL 并行时 1 项失败（摘要未保留），单独复跑全部通过、无竞态报告 |
| `CGO_ENABLED=1 CC=clang LITEPLAY_BROWSER_TEST=1 LITEPLAY_RELAY_DART=1 go test -p 1 -race -count=1 ./...` | 完整组合通过，无竞态报告 |
| `CGO_ENABLED=0 GOPROXY=off` 交叉 `go build -trimpath` 与 `go vet`（linux/arm64、linux/amd64、darwin/amd64） | 均通过 |
| WSL Ubuntu 运行 linux/amd64 测试二进制 | 首次双连跑中第二遍 TestReplacedVideo 报 SQLite 初始化失败，随后三次（含双连跑）全部通过，未复现；FFmpeg 缺失跳过 3 项、浏览器未启用跳过 4 项、Dart 未启用跳过 1 项。WSL 仍提示 systemd 用户会话未启动 |

### 失败与限制

- 本会话无 pwsh 7（仅 Windows PowerShell 5.1），`verify.ps1` 的 `#Requires -Version 7.0` 不满足，改用等价 Python 脚本覆盖相同断言。WebKit 需 build 2359，本机仅 2336，WebKit 用例本轮不可用。Node 为 22.23.4（历史记录为 24.13.0）。
- 两处偶发失败（竞态首跑、WSL 第二遍）均在单独复跑中消失，未保留首次详细日志，不能归因；后续阶段如复现需保留完整输出。
- 未接触真实媒体、线上中转、树莓派或公司服务器；未安装服务、未改防火墙/路由器/系统服务。合成字节不是可解码视频，播放回归沿用既有合成样本与浏览器用例。

### 下一步

- 阶段 B：`movesink` 只读目录枚举（dirId、空目录、越界拒绝、换盘失效）、绑定签发/兑换/撤销、`/move/v1` 独立鉴权分发（不放宽播放白名单）、Windows 引擎绑定导入与目录浏览。普通播放令牌不得获得搬移权限。

## 2026-12-28 · M20 阶段 B · 只读选目录与绑定撤销（无传输、无源删除）

### 交付

- 新增 `server/internal/movesink` 接收助手：卷登记（volumeId / 每次挂载随机 mountEpoch / 不可猜测 dirId）、`os.Root` + 逐段 Lstat 拒绝符号链接、联接、特殊文件与跨设备、只读目录枚举（游标绑定目录版本、空目录同样返回、暂存区 `.lpmove-keep` 排除）、一次性绑定签发（32 字节秘密、10 分钟有效、只存摘要）、事务内消费与同设备同凭据幂等恢复、独立 `move_devices` 鉴权、撤销与授权代次失效、范围收窄、SQLite 持久化（`_txlock=immediate`、单连接、事务内不再走池查询）。
- 网络层接入：`playbackOnly` 在白名单前精确分发 `/move/v1/`（兑换用一次性体证明，分发先于 Authorization 检查）；独立 Bearer 鉴权，播放令牌、管理 Cookie、扫码会话一律拒绝；拒绝查询串、Origin、Cookie、重复 Authorization；搬移不进入播放计数、流锁与播放额度。管理面 `move-status / move-settings / move-enroll / move-revoke` 复用现有管理会话与防跨站检查，绑定文件下载 `no-store`。`main.go` 新增 `-move-root / -move-volume / -move-alias`，默认关闭，播放行为零改动。
- 新增 `server/internal/movesource` Windows 发送端引擎：绑定导入校验（版本、有效期、端口、证书 SAN、指纹、未知字段、大小）、DPAPI 保护一次性秘密与长期凭据（`CRYPTPROTECT_UI_FORBIDDEN`，非 Windows 为明确标注的开发占位）、固定信任 TLS 1.3 客户端（不跳过验证、不接受跨主机重定向、拒绝明文）、兑换“先持久化凭据再发送”、响应丢失先核实身份再幂等恢复、瞬时网络失败保留待确认、撤销明确拒绝、Forget 清除本机状态。
- 新增 `server/cmd/liteplay-move` 当前用户模式 CLI：`import / enroll / status / dirs / forget`，默认状态目录 `%LOCALAPPDATA%\LitePlay\move`（项目外），输出不含令牌、秘密或本机绝对路径。阶段 B 不含任何传输、发布或源删除能力；`CanMove` 恒为 false。
- `moveproto` 补充共享 DTO（Limits / Capabilities / Crumb / DirEntry / DirPage / Device）与视频扩展名表（与 media.go 一致）。

### 实际验证（环境同阶段 A：Windows 10 x64，PowerShell 5.1，Go 1.26.12，Node 22.23.4，Playwright 1.63.0 经 NODE_PATH，系统 Chrome，FFmpeg 9.0.1，Flutter 3.50.4 / Dart 3.14.4，LLVM-MinGW 20261215，WSL Ubuntu）

| 命令（server 或 client 下） | 结果 |
| --- | --- |
| `gofmt -l .`、`go vet ./...`、`go mod verify`、`go build ./...` | 通过，all modules verified |
| `go test -count=1 ./...` | 全部通过（server 32.7s；movesink、movesource、moveproto、movetest、relay 均 ok） |
| `LITEPLAY_BROWSER_TEST=1 go test -count=1 ./...` | 通过，Chrome 面板、配对、会话、整盘浏览器用例正常 |
| `LITEPLAY_RELAY_DART=1 go test -p 1 -count=1 -run '^Test(DirectBufferedPlayback\|RemotePlayback\|RemoteReadOrder)$' .` | 3 项通过；合成中继探测 4194304 字节、1866.27 Mbps、首字节 3 ms |
| `python verify-loopback.py` | 通过：仅 127.0.0.1:8080、206 bytes 2-5/16、重启进度 1395000/3150000 ms 版本 1、样本哈希不变 |
| client：`dart pub get --enforce-lockfile --offline`、`flutter analyze --no-pub`、`flutter test --no-pub`、`dart run tool/buffer_check.dart` | 依赖锁定成功、分析无问题、28 项通过、缓冲检查 PASS |
| `CGO_ENABLED=1 CC=clang go test -p 2 -race -count=1 ./...` | 通过，无竞态报告 |
| `CGO_ENABLED=1 CC=clang LITEPLAY_BROWSER_TEST=1 LITEPLAY_RELAY_DART=1 go test -p 1 -race -count=1 ./...` | 完整组合通过，无竞态报告 |
| `CGO_ENABLED=0 GOPROXY=off` 交叉 `go build -trimpath`（windows/amd64 服务端与 CLI、darwin/amd64、linux/arm64、linux/amd64）、`go test -c -trimpath`（linux/amd64、linux/arm64）、`go vet`（linux/arm64、darwin/amd64）、`go version -m` | 均通过，目标平台核对一致 |
| WSL Ubuntu 运行 linux/amd64 测试二进制 `-test.v` | 47 项通过、8 项跳过（FFmpeg 缺失、浏览器与 Dart 未启用）、无失败 |
| CLI 冒烟（临时目录 + 合成绑定，用后清理） | 无参数退出码 2；未导入时 status/dirs 退出码 1；非法绑定拒绝；合法导入成功且不回显秘密；forget 退出码 0 |

新增测试 22 项：movesink 8 项（一次性兑换、鉴权与撤销、目录枚举、越界拒绝、换盘失效、离线、卷登记与重启、范围与暂存区）；网络层 7 项（默认关闭、角色矩阵、兑换与浏览、撤销、管理防护、播放隔离、范围收窄）；引擎 5 项（导入校验、兑换丢失恢复含瞬时失败、恢复期撤销拒绝、别名校验、Forget）；端到端 2 项（真实 TLS 导入→兑换→能力→浏览，CanMove 恒 false 且播放额度零消费；指纹不符本地拒绝、错误证书与明文端点 TLS 拒绝、撤销后 REVOKED）。Windows 引擎测试实际走 DPAPI 保护往返。

### 失败与修复

- httptest 默认证书为 CA，绑定校验按设计拒绝 CA 证书，端到端首跑报“证书无效”；改用自签叶子证书（SAN 127.0.0.1）构造 TLS 服务后通过。
- CLI 首版把命令前的 `-data` 当作命令，冒烟发现后改为全局前置解析，复测通过。
- 引擎恢复分支原未清除一次性秘密、且把瞬时网络失败当作撤销处理；已修复为身份确认后清除秘密、Retryable 保留待确认状态。
- 测试夹具闭包自引用 `ts :=` 编译错误，改为先声明后赋值。

### 实机待测与限制

- CLI 经真实中转（7099 TLS 隧道）的兑换与浏览未实机验证；本轮端到端用本地自签 TLS 等价覆盖。DPAPI 跨用户/跨机器解密拒绝未实机验证（设计预期拒绝）。
- 只读保护的第二真实 SMB 客户端验证、树莓派真实换盘/离线、管理页搬移卡片 UI（阶段 E）未测。`CanMove` 恒 false，代码中不存在传输、发布或源删除路径。
- 未接触真实媒体、线上中转、树莓派或公司服务器；未安装服务、未改防火墙/路由器/系统服务。测试仅用临时目录与合成数据。

### 下一步

- 阶段 C：仅复制传输（持久队列、分块 durableOffset、暂停恢复、回读校验、无覆盖发布、整批回执、独立月额度账本、播放优先与块间限速），按 C01–C13 验收，仍无任何源删除路径。

## 2026-12-28 · M20 阶段 C · 仅复制传输与发布（无源删除）

### 交付

- `movesink` 接收端补齐批次/文件/分块持久化（move_batches、move_files、move_chunks、move_preflight、move_quota、move_receipts、move_ops）。冻结清单摘要为两端共享的规范 JSON SHA-256；创建批次预留 2 倍总长（暂存+保护副本）并随 durable 下降，余量 max(2 GiB, 卷容量 2%)。分块协议元数据在固定头、正文原始二进制，禁止压缩与多段封装；durableOffset 权威，重放分类：同块返回原结果，部分重叠、不同内容、跳写、超长拒绝。写入顺序固定为读满校验 → WriteAt → Sync → 块索引+断点+额度核销同事务检查点 → 响应；瞬时写入失败不终态化批次，重启截断多余尾部。
- 独立月搬移账本：接收前预留、按实际收到字节入账、重发计网络消耗、按块开始时间归属家庭时区自然月、崩溃预留核销为已用；与播放额度完全分离。
- 收齐后后台全文件回读（1 MiB 流式+进度刷新），发布意图持久化 → 逐文件闸门（取消/暂停/授权/目录复核）→ 独立保护副本（复制+Sync+回读核验）→ 无覆盖重命名（Linux renameat2 RENAME_NOREPLACE、Windows MoveFileExW flags=0、macOS renamex_np RENAME_EXCL，均不做竞态的“先检查后覆盖”）→ 正式文件身份+长度+完整回读 → 整批 COMMITTED。回执绑定一次性挑战，逐项核对集合、长度、摘要、身份、代次、卷、目录；旧回执脱机不可授权删除。
- 崩溃对账：暂存长于账本截断到 durable（仅限本任务暂存），短于账本或身份异常转 review，publish_intent 未完成按意图+身份+哈希对账，正式文件永不截断。Windows 目录句柄不支持 FlushFileBuffers（ACCESS_DENIED），NTFS 元数据日志保证目录项持久化，syncDir 在 Windows 为空操作、Linux 用 fsync。
- 网络层新增 `/move/v1` preflight/batches/status/seal/publish/receipt/pause/resume/cancel POST 与 chunk PUT，沿用阶段 B 独立鉴权与白名单前精确分发；搬移不进入播放计数、流锁与播放额度。播放优先 busyProbe：活跃流或最近 5 秒读取窗口 → PLAYBACK_BUSY 429 retryAfterMs 2000。管理面 move-settings（额度/限速）、move-maintenance（cleanup-staging，仅归属明确的废弃半成品，未识别文件与硬链接保留）。
- 发送端 `movesource`：Prepare 流式哈希前后核对源身份，拒绝零字节、非视频、非常规文件与批内重名；任务本机持久化；Submit 预检→提交，仅同批同摘要可重放；Run 只信服务端 durableOffset 续传，续传前重验源身份（大小+mtime），退避 2→60 s ±25% 抖动，块间限速，seal→回读轮询→发布→COMMITTED 轮询→新鲜挑战回执逐项核对。Pause/Resume/Cancel 停在分块或单文件边界。
- CLI 新增 copy/resume/task/pause/cancel（-mbps/-chunk，Ctrl+C 受控取消）；批次编号完整显示以便续传定位。`CanMove` 恒 false，代码中不存在任何源删除路径。
- 能力响应 Limits.ChunkBytes 改为可接受块上限 MaxChunk（4 MiB），建议默认值仍为 512 KiB（发送端默认不变）；大文件可显式协商到上限，摊薄每块同步+检查点的固定开销。

### 实际验证（环境同阶段 A/B：Windows 10 x64，PowerShell 5.1，Go 1.26.12，Node 22.23.4，Playwright 经 NODE_PATH，系统 Chrome，FFmpeg 9.0.1，Flutter 3.50.4 / Dart 3.14.4，LLVM-MinGW 20261215，WSL Ubuntu；C 盘 SATA SSD，剩余约 54 GiB）

| 命令（server 或 client 下） | 结果 |
| --- | --- |
| `gofmt -l .`、`go vet ./...`、`go mod verify`、`go build ./...` | 通过，all modules verified |
| `go test -count=1 ./...` | 全部通过（server 38.2s；movesink 20.4s 含 19 项；movesource、moveproto、movetest、relay 均 ok） |
| `LITEPLAY_MOVE_LARGE=1 go test -count=1 -timeout 15m -run '^TestMoveCopyLargeFile$' -v .` | 通过：4296201863 字节（4 GiB+1234567）稀疏合成文件，耗时 5m44s；头部、跨 2^32 边界、尾部确定性字节回读一致，稀疏区全零，权威偏移=全长，目标/源/保护副本独立哈希一致，播放计数与额度零污染，哨兵未受影响 |
| `LITEPLAY_BROWSER_TEST=1 go test -count=1 ./...` | 通过（首跑 TestWholeVolumeBrowser 遇 Chrome 不安全端口，修复后复跑通过，见下） |
| `LITEPLAY_RELAY_DART=1 go test -p 1 -count=1 -run '^Test(DirectBufferedPlayback\|RemotePlayback\|RemoteReadOrder)$' -v .` | 3 项通过；家庭直连 2 次 GET、524288 字节与 M19 一致；回环探测 1443.13 Mbps、首字节 3 ms |
| `python verify-loopback.py` | 通过：仅 127.0.0.1:8080、206 bytes 2-5/16、重启进度 1395000/3150000 ms 版本 1、样本哈希不变 |
| client：`dart pub get --enforce-lockfile --offline`、`flutter analyze --no-pub`、`flutter test --no-pub`、`dart run tool/buffer_check.dart` | 依赖锁定成功、分析无问题、28 项通过、缓冲检查 PASS |
| `CGO_ENABLED=1 CC=clang go test -p 2 -race -count=1 ./...` | 通过，无竞态报告（首跑检出测试变量竞态，修复后复跑通过） |
| `CGO_ENABLED=1 CC=clang LITEPLAY_BROWSER_TEST=1 LITEPLAY_RELAY_DART=1 go test -p 1 -race -count=1 ./...` | 完整组合通过，无竞态报告 |
| `CGO_ENABLED=0 GOPROXY=off` 交叉 `go build -trimpath`（windows/amd64 服务端与 CLI、darwin/amd64、linux/arm64、linux/amd64）、`go test -c -trimpath`（linux/amd64、linux/arm64）、`go vet`（linux/arm64、darwin/amd64）、`go version -m` | 均通过（首跑 darwin 因 Linux 专用 API 失败，平台拆分后复跑通过） |
| WSL Ubuntu 运行 linux/amd64 测试二进制 `-test.v`（多次） | 52 项通过、9 项跳过（FFmpeg 缺失 2、浏览器未启用 4、Dart 未启用 1、TestDirectPlan 1、大文件门控 1）、0 失败；多次运行用例集合一致 |
| CLI 离线冒烟（临时目录+合成绑定，用后清理） | 无参数退出码 2；未导入时 status/dirs/copy 退出码 1；无任务 resume、无 -batch 的 task 退出码 1；非法绑定拒绝；合法导入退出码 0 且不回显一次性秘密；导入后 status 显示未兑换；forget 退出码 0 |

新增测试 17 项：movesink 11 项（全链路、重放规则、块边界 ±1/整倍数、三段故障注入崩溃对账、回读期篡改、同名冲突发布、额度账本与崩溃核销、取消与归属清理、慢回读短请求、批量上限 100/101、播放优先）；server 传输 5 项（多来源端到端、断网续传复用同一钉扎证书、上传中取消、播放优先端到端、Prepare 危险样本拒绝）；大文件 1 项（LITEPLAY_MOVE_LARGE=1 门控）。

### 失败与修复

- 大文件首跑 10 分钟上下文超时。临时微基准（用后删除）定位：每块固定持久化开销约 50 ms（两次 FULL 同步事务+暂存 FlushFileBuffers，本机 SATA SSD），发送端每块新建 TLS 连接另加约 20 ms；512 KiB×8193 块仅上传即约 10 分钟。修复：能力响应 ChunkBytes 公布可接受上限 4 MiB（建议默认 512 KiB 与发送端默认不变），大文件测试显式协商 4 MiB，总耗时降至 5m44s。块大小随链路速率自适应、连接复用为后续优化项，未改每块同步+检查点的持久化顺序。
- darwin 交叉构建报 `unix.Renameat2` 未定义：identity_unix.go（unix 标签）含 Linux 专用 API。拆分为 identity_linux.go（renameat2）与 identity_darwin.go（renamex_np RENAME_EXCL），共享部分留在 identity_unix.go。macOS 接收端非部署目标，行为待实机验证。
- Chrome 报 ERR_UNSAFE_PORT：httptest 随机端口恰落在 6666（Chrome 不安全端口名单）。三个 verify-*.cjs 的 chromium.launch 增加 `--explicitly-allowed-ports=<测试端口>`，复跑通过。
- 竞态首跑报告 TestMoveCopyPlaybackPriority 的测试 busy 布尔跨协程读写竞态，改用 atomic.Bool，两组竞态复跑均无报告。
- Dart 三项首跑失败因 PATH 未含 flutter/bin（环境遗漏，非代码问题），加入后通过。
- CLI 批次编号原只显示前 8 位，resume/task/pause/cancel 无法定位；改为完整显示（批次编号非凭据，访问仍需设备凭据）。

### 实机待测与限制

- C01–C13 中 C01（100/101/多来源）、C03（块边界与 >4 GiB）、C04（重放分类）、C05/C10（故障注入崩溃对账）、C08（篡改回读）、C09（同名冲突）、C11（慢回读短请求）、C12（上传中取消）、C13（归属清理）已有确定性测试。C02 危险样本当前依赖冻结前拒绝与“无删除路径”，硬链接/额外数据流/云占位识别属阶段 D 删除闸门；C06 长离线与切换网络、C07 真实盘满/数据库写入失败、C12 校验与发布期间取消的专用用例、C13 保留期自动过期仍待补充或实机。
- CLI 经真实中转（7099 TLS 隧道）的 copy/resume 未实机验证；本轮端到端用本地自签 TLS 等价覆盖。第二真实 SMB 客户端并发写、真实 ENOSPC、DPAPI 跨用户/跨机器、macOS 接收端均未测。
- 未接触真实媒体、线上中转、树莓派或公司服务器；未安装服务、未改防火墙/路由器/系统服务。测试仅用临时目录与合成数据；大文件为稀疏合成字节，不是可解码视频，播放回归沿用既有合成样本与浏览器用例。

### 下一步

- 阶段 D：搬移删除闸门（清单冻结、新鲜回执+挑战、cleanup-check/cleanup-result 许可、按句柄删除 CreateFileW→FileIdInfo→删除意图→SetFileInformationByHandle(FileDispositionInfo)→关闭核实→结果入库、保护副本生命周期），D01–D18 全部通过后才开放搬移。

## 2026-12-28 · M20 阶段 D · 搬移模式与删除闸门（D01–D18 确定性测试通过）

### 交付

- 接收端 `movesink` 清理许可与对账（cleanup.go）：`/move/v1/cleanup-check` 在设备鉴权、批次 committed 且 mode=move、未取消、回执逐项核对（摘要/提交版本/目录/卷/代次）、正式目标已发布且身份匹配后启动核验作业；作业对正式目标与保护副本分别做身份+大小+mtime+全哈希复核（保护副本另要求 nlink==1），锁内再复核授权/代次/回执/目录/双方身份后落许可（含双方 size/mtime 共 13 列）。许可 TTL 2 分钟，绑定挑战+身份+代次；同挑战幂等返回、失败稳定报错，新挑战重新核验；**只有 deleted 是终态**，failed/unknown 可用新挑战重验重发。`cleanup-result` 不再复核设备授权（撤销后仍可对账），actionID 匹配、同结果幂等、异结果拒绝；汇总区分已清理/保留/未知三计数，无记录计保留。
- 保护副本生命周期：默认保留期 24 小时；`move-maintenance release-protect` 逐份再验身份+全哈希后单份释放，绝不递归；被篡改副本拒绝释放。`CanMove` 改为随 writable（只读接收端拒绝搬移，D18），复制模式不受影响；批次 mode 持久化，重放时摘要或模式不一致拒绝（D04）。
- 发送端 `movesource` Windows 受控句柄原语（identity_windows.go）：CreateFile（GENERIC_READ|DELETE|READ_CONTROL，仅 FILE_SHARE_READ 共享、排除写/删除共享，FILE_FLAG_OPEN_REPARSE_POINT）→ FileIdInfo（128 位对象 ID+卷序列号）→ 父目录对象 ID+属性快照 → FindFirstStreamW/FindNextStreamW 查 ADS（仅允许 ::$DATA）→ nlink==1 → 句柄内 1 MiB 流式全哈希 → 哈希后复核身份。身份快照 `v1-卷-对象-父-父属性-大小-mtime-nlink-属性`；FAT32 无 FileIdInfo 拒绝搬移；重解析点/目录/硬链接/ADS 一律拒绝。删除用 SetFileInformationByHandle(FileDispositionInfo)，关闭后 probePath 分类：gone/different→deleted、same→failed。非 Windows 平台为占位错误（identity_other.go），不存在删除路径。
- SQLite 清理账本（ledger.go，move-ledger.sqlite，与接收端同 DSN 纪律：immediate 事务/busy_timeout 5s/单连接/FULL 同步）：cleanup_batches + cleanup_ledger（phase pending/intent/done、result、许可挑战/有效期、notified）。failed 行重试前重置 pending；通知丢失 notified=0 重入重发；事务内不走池查询。
- 删除闸门编排 RunCleanup（cleanup.go）：mode 校验（copy 拒绝，D01）→ 账本幂等/终态 → 通知重发 → Capabilities.CanMove → BatchStatus（cancelled 拒绝、未 committed 可重试）→ **整批屏障**（全部受控句柄+身份快照+ADS，任一失败整批保留；intent 无结果行先 probePath 崩溃对账，gone/different→unknown 整批停止待用户确认，绝不按同名补删）→ 账本 preflight → FreshReceipt → pending 项全哈希+身份复核 → cleaning → 逐文件：身份复核 → 随机挑战 waitPermit 轮询 → 许可四字段核对 → 写删除意图 → 最后检查（取消/身份/许可有效期）→ 按句柄删除 → 关闭 → 核实 → 写结果 → 通知 Pi，**任一失败即停**；finalize 把 pending 计入保留，状态 done/partial/unknown/kept/cancelled。
- 清理运维：cleanup-status/retry/cancel/keep/confirm。取消在无账本行时也可落 cancelled；keep 把未清理项标 kept（本地决定，不通知）；confirm 仅对 unknown 批次由用户逐项确认 deleted/kept，deleted 补报 Pi；retry 只处理剩余项，deleted 永不重删。故障注入钩子（faultDelete/faultAfterDelete/faultAfterClose）为包内变量，生产 nil。
- CLI 新增 `move`（无 -yes 拒绝并显示清单；runMove=Run+RunCleanup+三计数报告）与 cleanup-status/retry/cancel/keep/confirm（-file/-result）；resume 对 move 任务提示 cleanup-retry；dirs 显示“当前目录引用”；status 提示改“目标保护不可用”。网络层新增 cleanup-check/cleanup-result POST 路由，preflight/batches 增加 mode（缺省 copy），batchStatus 响应附 cleanup 汇总。
- D01–D18 覆盖：D01 复制不删（引擎+接收+端到端）；D02/D03 未提交/核验失败拒绝；D04 模式重放拒绝；D05 六种回执异常；D06 状态查询先行（statusDown 劫持）；D07 同长度覆盖被许可复核捕获且保护副本完好；D08 撤销停发许可仍可对账；D09 同大小同时间替换；D10 同对象改写/硬链接/ADS；D11 独占句柄整批保留；D12 共享规则阻止写/改名/删；D13 第 2 个失败即停+重试只处理剩余；D14 四个宕机点分类；D15 取消与永久保留；D16 旧路径新对象不触碰；D17 重启幂等+通知丢失重发；D18 只读/CanMove=false 拒绝。

### 实际验证（环境同阶段 A/B/C：Windows 10 x64，PowerShell 5.1，Go 1.26.12，Node 22.23.4，Playwright 经 NODE_PATH，系统 Chrome，FFmpeg 9.0.1，Flutter 3.50.4 / Dart 3.14.4，LLVM-MinGW 20261215，WSL Ubuntu；C 盘 SATA SSD，剩余约 54 GiB）

| 命令（server 或 client 下） | 结果 |
| --- | --- |
| `gofmt -l .`、`go vet ./...`、`go mod verify`、`go build ./...` | 通过，all modules verified |
| `go test -count=1 ./...` | 全部通过（server 47.6s；movesink 27.8s；movesource 9.6s；moveproto、movetest、relay 均 ok） |
| `LITEPLAY_MOVE_LARGE=1 go test -count=1 -timeout 15m -run '^TestMoveCopyLargeFile$' -v .` | 通过：4296201863 字节稀疏合成文件，4 MiB 块协商，耗时 5m13s；仍为仅复制回归（源保留），搬移删除链路由端到端与单元测试覆盖 |
| `LITEPLAY_BROWSER_TEST=1 go test -count=1 ./...` | 通过（91s；首跑与大文件测试并发时 TestHostBrowser 受 I/O 干扰失败，单独复跑通过，见下） |
| `LITEPLAY_RELAY_DART=1 go test -p 1 -count=1 -run '^Test(DirectBufferedPlayback\|RemotePlayback\|RemoteReadOrder)$' -v .` | 3 项通过；回环探测 1848.96 Mbps |
| `python verify-loopback.py` | 通过：仅 127.0.0.1:8080、Range、重启进度、样本哈希不变 |
| client：`dart pub get --enforce-lockfile --offline`、`flutter analyze --no-pub`、`flutter test --no-pub`、`dart run tool/buffer_check.dart` | 依赖锁定成功、分析无问题、28 项通过、缓冲检查 PASS |
| `CGO_ENABLED=1 CC=clang go test -p 2 -race -count=1 ./...` | 通过（63.4s），无竞态报告 |
| `CGO_ENABLED=1 CC=clang LITEPLAY_BROWSER_TEST=1 LITEPLAY_RELAY_DART=1 go test -p 1 -race -count=1 ./...` | 完整组合通过（104.5s），无竞态报告 |
| `CGO_ENABLED=0 GOPROXY=off` 交叉 `go build -trimpath`（windows/amd64 服务端与 CLI、darwin/amd64、linux/arm64、linux/amd64）、`go test -c -trimpath`（linux/amd64、linux/arm64）、`go vet`（linux/arm64、darwin/amd64）、`go version -m` | 均通过 |
| WSL Ubuntu 运行 linux/amd64 测试二进制 `-test.v` | server 52 项通过、9 项跳过、0 失败；movesink 30 项通过、0 跳过、0 失败（首跑 /mnt/c 未就绪与管道日志丢失，单命令内复制+运行+重定向复核一致） |
| CLI 离线冒烟 + 在线冒烟（临时目录+合成数据，用后清理） | 离线：move 无 -yes 拒绝、清理命令无账本时中文报错；在线：自建 127.0.0.1:7099 监听（绑定协议硬性要求 7099），go build CLI 二进制后 import→enroll→move -yes→cleanup-status 全链路通过，批次号完整显示，秘密不回显 |

新增顶层测试 32 项：movesink 11 项（copy 拒绝、许可生命周期/过期、目标篡改、撤销对账、结果规则、保护副本生命周期/篡改、failed 重试、模式重放、只读拒绝）；movesource 18 项（copy 不删、幂等、未提交拒绝、核验失败、六种回执异常子测试、状态先行、许可拒绝/绑定三异常、同大小同时间替换、同对象改写+硬链接+ADS、独占句柄、共享规则阻止、第 2 个失败即停+重试、四宕机点子测试、取消与永久保留、旧路径新对象、无保护拒绝、通知丢失）；server 3 项（真实钉扎 TLS 端到端搬移+清理+保护副本释放+重启幂等、copy 模式源保留、CLI 在线冒烟）。

### 失败与修复

- 许可快速复核漏判原地改写（D07 首跑失败“改写后核验应失败: done”）：fileKey 只含卷+对象 ID，同对象同长度覆盖被误判身份未变而幂等返回旧许可。修复：move_cleanups 增加 target/protect 的 size/mtime 四列，签发时记录，快速复核与签发前复核均比较四项（对象 ID+大小+mtime）。
- 冻结即报“源文件已变化”：identityOfHandle 不填父目录字段，快照 String() 与哈希后复核永远不等。修复：identityOfHandle(h, path) 内部调 parentIdentity 补全父对象 ID+属性，四处调用点同步。
- failed 项重试无效（D13/D16 首跑失败）：writeLedgerIntent/Result 的 WHERE result='' 对已 failed 行不生效。修复：RunCleanup 入口通知重发后把 failed 行重置 pending。
- 接收端 failed 后新挑战拿不到许可：CleanupCheck/runCleanupVerify 把任何非空 result 当终态。修复：只有 deleted 终态；签发 UPSERT 重置 result=''；recordCleanupFailure 加 WHERE result<>'deleted' 防轮询忙循环。
- 崩溃后原件缺失在屏障误报 DeleteDenied：屏障对 intent 无结果行先 probePath 分类，gone/different→unknown 整批停止待用户确认，绝不按同名补删（D16）。
- finalize 漏计保留（TestCleanupPermitDenied Retained=1 非 2）：pending 项未计入保留，finalize 补 retained+=pending。
- 编译与断言修正：x/sys 导出名为 windows.CreateFile（非 CreateFileW）；测试 ts 闭包自引用改先声明后赋值；q["batchId"] 补类型断言；CLI 冒烟批次号解析限定“已登记”行；引擎测试夹具补 ImportBinding+token.bin；TestCleanupSourceReplaced/HandleUnavailable 断言改查剩余项与 Lstat；阶段 C 的 CanMove 恒 false 断言按阶段 D 语义更新。
- CLI 在线冒烟“端点端口不符”：ParseBinding 硬性要求 RelayPort==7099，测试改为自建 7099 监听（端口被占用则 Skip）。TestMoveDeniedWhenTargetReadOnly 因同数据目录双实例冲突设计不当，删除，改引擎假端 CanMove=false 覆盖 D18。
- 浏览器组合首跑 TestHostBrowser 失败（401+#enter not stable）：与大文件测试并发 I/O 致 Chrome 不稳定；大文件结束后单独复跑通过，完整浏览器套件无并发复跑全绿，判定环境干扰非代码回归。
- WSL 首跑计数 51 且管道日志丢失（/tmp 跨会话清理+systemd 警告）：单命令内 cp+运行+重定向复核 52/9/0；movesink 二进制首跑 cp 失败因 /mnt/c 未就绪，重试 30/0/0。

### 实机待测与限制

- D01–D18 全部有确定性测试（临时目录+合成数据+故障注入）。D07 的真实第二 SMB 客户端并发写未实机验证，当前保护措施为保护副本+删前全哈希重核验+许可 size/mtime 复核；真实中转 7099 隧道的 move/cleanup 全链路未实机（本轮在线冒烟为本地自建 7099 监听+自签钉扎 TLS 等价覆盖）。
- 大文件搬移+删除组合未用 4 GiB 样本覆盖（大文件测试仍为仅复制回归）；删除闸门与文件尺寸无关（流式哈希），但大样本搬移全链路留待实机。DPAPI 跨用户、真实 ENOSPC、树莓派真实换盘、macOS 接收端仍未测。
- 未接触真实媒体、线上中转、树莓派或公司服务器；未安装服务、未改防火墙/路由器/系统服务。测试仅用临时目录与合成数据，用后清理。

### 下一步

- 阶段 E：可运维交付（SCM 服务模式+命名管道 SID 鉴权、Flutter 搬移界面、管理页搬移卡片、agent.py 助手生命周期、签名升级包构建号 2001、回退说明）。F 中转迁移需公司授权，不在本轮范围。

## 2026-12-28 · M20 阶段 E 第一部分（E1 宿主 + E2 管理器 + E3 管理页；E4/E5 未做）

### 交付

- **E1 movehost 宿主包**（`server/internal/movehost/`，19 项测试）：portable 协议/宿主核心（4 字节大端分帧、1 MiB 上限、严格 JSON、18 操作、预览 10 分钟 TTL、confirm 一次性幂等、4096 事件环+gap 提示）＋ Windows 命名管道（`PIPE_REJECT_REMOTE_CLIENTS`、每消息 SID 复核、`ImpersonateNamedPipeClient` 调用者权限包裹文件操作、令牌链复制独立寿命）＋ SCM 服务（默认 LocalService 低权限、手动启动、安装/卸载须 `-yes`、卸载保留数据目录）＋ 单实例独占锁（进程死亡自动释放）。当前用户模式（LocalAppData）与服务模式（ProgramData）共用引擎与串行队列。CLI 新增 `serve/host-info/service-install/uninstall/start/stop/status`。
- **E2 move_ui Flutter 管理器**（独立于播放客户端构建）：原始 dart:ffi 命名管道客户端（阻塞 I/O 在 Isolate，不阻塞 UI）、GetOpenFileNameW 多选文件选择器、绑定导入/指纹核对/兑换、授权目录浏览、预览与搬移确认（设计原文文案、三出口）、任务暂停/继续/取消、清理三计数与重试/永久保留、宽屏分栏/窄屏标签页。依赖全部来自本地缓存（ffi 2.2.0、material_ui 1.14.0），离线可解析。
- **E3 管理页视频搬移卡片**（远程播放页下，文件共享页跳转链接）：默认开关+依赖项逐项显示、搬入范围/最大速率/本月搬移额度（与播放上限分开）/播放优先、绑定签发（仅下载不回显秘密）/作废/设备撤销、接收队列聚合（默认隐藏片名目录，管理员按需展开）、清理暂存（未提交暂存+过期保护副本，归属可证才清理）、媒体刷新。服务端新增 `movesink.AdminBatches/AdminBatchDetail` 与 `move-batch` 管理端点（沿用会话+防跨站）。

### 实际验证

| 命令 | 结果 |
| --- | --- |
| `go test ./...`（含 E3 改动，空闲负载） | 全部通过：server 55.0s、movesink 36.4s，movehost/moveproto/movesource/movetest/relay 通过（缓存） |
| movehost 包 19 项（portable 12 + Windows 7：管道允许/拒绝/首实例/SID 模拟/Runner 停止/服务处理器/搬移+只读拒绝） | 通过 |
| `CGO_ENABLED=1 CC=clang go test -race ./internal/movehost/`；`-race -run TestMoveAdmin .` | 4.4s / 4.5s，无竞态报告 |
| `flutter analyze --no-pub`（move_ui） | No issues found |
| `LITEPLAY_MOVE_BIN=<临时>/liteplay-move.exe flutter test --no-pub` | 16 项全过：widget 9（确认文案/三计数/禁用态/窄屏/绑定面板/版本拒绝）+ 文件选择器 5（parseMultiSelect、OPENFILENAMEW x64=152 字节）+ 管道集成 2（Dart↔Go 真实命名管道 hello/tasks/events/未绑定 status 报错/关闭后拒绝） |
| `LITEPLAY_BROWSER_TEST=1 NODE_PATH=<复用 playwright> go test -run TestHostBrowser` | 通过 13.0s：搬移卡片默认关闭→启用→额度独立→绑定下载（秘密不回显断言）→作废→队列/暂存空态→媒体刷新→停止接收；375/320/768 窄屏无横向溢出 |
| `GOOS=linux GOARCH=arm64`、`GOOS=darwin GOARCH=arm64`、`GOOS=windows GOARCH=amd64` `go build ./...` + `go vet ./...` | 均通过 |
| CLI 冒烟（临时目录） | host-info 发现信息正常、host.json 无秘密、第二实例独占锁拒绝、serve 当前用户模式启动正常 |
| `flutter build windows --no-pub` | 失败："Unable to find suitable Visual Studio toolchain"——本机未装 VS Build Tools，如实标记待实机，不冒充已构建 |

### 失败与修复

- 全量回归首跑（与 Flutter 测试并行）TestRunnerStop/TestCleanupFailedRetry 超时，movesink 包 288s（正常约 25s）：判定并行负载干扰；空闲复跑 movehost 2.1s、movesink 23.8s 通过，含 E3 的全量回归全绿。
- E1：ImpersonateNamedPipeClient 要求先读客户端消息→Accept 预读首帧移交宿主；拒绝路径写应答死锁→只断开；OpenThreadToken 需 TOKEN_DUPLICATE；挂起 ReadFile 时跨线程 CloseHandle 死锁→重叠 I/O+100ms 关闭自检+CancelIoEx，Close 只 shutdown+唤醒自拨号。
- E2：`Isolate` 未定义→补 dart:isolate；此 Flutter 版本弃用 flutter/material→改用官方 material_ui；Isolate.run 闭包经上下文链捕获 this（含 Future，不可发送）→静态辅助方法只捕获句柄与帧；ListTile 在 ColoredBox 内断言→面板改 Material；窄屏测试 Tab 与面板标题同名重复匹配→descendant 查找。
- E3：admin.css 对全部 `a` 设 white-space:nowrap，窄屏跳转链接横向溢出→`.formCard p a` 允许换行；movesink 单连接池嵌套查询会占满连接→AdminBatches 先关闭行集再逐批统计清理计数。

### 实机待测与限制

- 真实第二 Windows 账户管道 ACL 拒绝（A08）、服务安装/账户隔离（A09/A10）、DPAPI 跨用户：本机 SCM 访问受限（service-status Access denied），服务命令面向获准管理员的测试机。
- Windows 桌面构建需 VS Build Tools；move_ui 实机 UI、125%/150% 缩放与键盘操作（E08）待实机。
- 真实第二 SMB 客户端并发写（D07）、真实中转 7099 全链路、大文件搬移+删除组合、树莓派真实换盘仍未测。
- 未接触真实媒体、线上中转、树莓派或公司服务器；未安装服务、未改防火墙/路由器/系统服务。测试仅用临时目录与合成数据。

### 下一步

- E4：agent.py 接收助手生命周期（切盘/卸载/回退/重启前停止接收、安全停点）+ build-appliance.py 构建号 2001 待签产物与 SHA-256 清单（无私钥不冒充签名包）+ test-host.py 扩展。
- E5：运维/回退文档（Windows 两模式安装/权限/升级/暂停/卸载/日志、Pi 签名升级与回退）+ 全量回归矩阵 + 阶段 E 汇总提交。
- F 中转迁移需公司授权，不做。

## 2026-12-28 · M20 E3 独立复核（5c0519e，未通过）

复核范围为 0bd9f77 之后的 7 次提交，重点核查源删除、策略持久化、额度和宿主退出。仅用 Windows amd64、PowerShell 7.7.0、Go 1.26.12、CGO_ENABLED=0、临时合成文件与回环假端。未修改产品代码，未连接实际服务器或安装服务。E4/E5 尚未实施。**当前版本禁止用于真实源文件清理。**

### 失败与复现

- D15 阻断。在请求整批回执时，分别调用 KeepCleanup 和 CancelCleanup，等待调用成功才返回回执。两次测试各 2 份合成源均被删除。永久保留用例最终仍报告清理 0、保留 2。见 server/internal/movesource/cleanup.go 的 RunCleanup 无条件写入 batchCleaning，以及 ledger.go 的状态和意图更新未验证受影响行数。须串行化同批否决与删除授权，保证已确认的否决不被旧任务覆盖。写入意图未命中时禁止调用删除。补测回执、哈希、许可、删除前及重启恢复各停点。
- 接收策略阻断。先保存开启和 4 GB，再保存关闭和 2 GB，两次均返回成功。第二次磁盘仍为开启和 4 GB，版本号落后一版。server/move.go 在赋值 next 前保存了旧设置。须确保落盘、作用域与运行状态一致，并验证重启和写盘失败。
- E03 计量失败。声明 1000 字节，读取 700 字节后中断，movesink/chunk.go 将用量结算为 0。应按实收结算且不推进持久进度。
- server 下 `go test -count=1 -p 1 ./...` 仅 movehost 包失败，TestRunnerStop 超时且实例锁未及时释放。单独 `go test -run '^TestRunnerStop$' -count=3 -timeout=45s -v ./internal/movehost` 仍有 1 次失败、2 次通过。不能归因于并行测试负载。检查挂起的管道读和停止唤醒。
- 前三项使用项目外的 Go overlay，执行 `go test -overlay <映射文件> -v -run '^TestAudit' -count=1 . ./internal/movesource ./internal/movesink`，两轮均复现。复现包 LitePlay-E3-audit-5c0519e.zip 含三个测试文件和说明，未纳入仓库。

### 其他结果与后续

- server 下 `go build -o <临时目录>/liteplay-move.exe ./cmd/liteplay-move` 成功，设置 LITEPLAY_MOVE_BIN 后，move_ui 下 `flutter analyze --no-pub` 和 `flutter test --no-pub --reporter expanded` 通过 16 项，含真实本机管道往返。
- 静态复核还发现 movehost/host.go 在任务令牌复制失败时仍可按宿主身份执行。应拒绝任务。move.go 未根据 PlaybackPriority 切换探针，movesource/transfer.go 对显式正速率未取管理员上限。须补齐身份失败和策略生效测试。
- 下一步先修复上述问题并将回归用例纳入测试，再继续 E4/E5。仍待 Windows 双账户与服务退出、真实桌面、树莓派接收助手隔离、换盘、SMB 并发及播放回归验证。此次未重跑浏览器或实机验收。

## 2026-12-28　M20 接手与 E4、E5 隔离测试包

以 5c0519e 为基线。仅使用本机临时目录、合成样本、回环网络、临时测试卷和模拟系统命令。未连接线上环境，未安装或切换服务，未触碰真实下载或媒体盘。Git 已忽略 .workbuddy 目录，git check-ignore -v 命中且 git ls-files 无记录。

### 已实现

- 将前次复核中的失败用例纳入仓库。Windows 清理按批次记录运行代次，核对更新行数，在删除前串行处理否决和最终调用。回执、逐项许可、删除前共三处分别测试取消和永久保留，再模拟重启核对原件。结果不明时保留人工对账，无法撤回已经进入系统删除调用的动作。
- 修复接收开关保存落后一版、断流少算、授权子目录越界、重启后已提交批次回执、播放优先与客户端限速。发送端复用同一证书绑定的连接池。修复管道退出阻塞，令牌复制失败时拒绝任务。绑定选择器仅显示 .lpmove，两端展示相同短指纹。
- 常驻版用受管 Samba 写盘身份启动独立助手，经继承的 Unix socketpair 接入原有服务。启动时核对共享模板、挂载与身份，隔离暂存和保护目录。旧共享需先重新应用原范围。接收默认关闭。管理页面、播放进程及外网协议沿用原入口，不增加公网端口。
- 提供 Windows x64 便携构建脚本、当前用户一键入口、既有项目密钥签名的 ARM64 2001 包、全新安装器以及 [操作指南](docs/MOVE_OPERATIONS.md)。仅供隔离测试，不代表通过整个 MOVE_ACCEPTANCE 矩阵。

### 环境与验证

Windows amd64，PowerShell 7.7.0，Go 1.26.12，Flutter 3.50.4，Dart 3.14.4，LLVM-MinGW 20261215，WSL Ubuntu amd64。Go 使用本地缓存，普通构建禁用 CGO，竞态检查使用 clang。命令分别在所述目录执行。

- server 下设置 LITEPLAY_BROWSER_TEST=1、LITEPLAY_RELAY_DART=1，执行 `go test -count=1 -timeout=300s -p 1 ./...` 及 `go vet ./...` 最终全部通过。此前 TestWholeVolumeBrowser 在填写管理码、点击登录两个不同步骤各超时一次，TestCleanupPermitExpiry 在测试夹具准备时超时一次。后续单独安排整轮串行测试通过，未放宽超时或跳过失败用例。管理中心浏览器用例检查签发和作废，新增页面短指纹与下载文件一致的断言。
- server 下 `go test -count=20 -run 'TestRunnerStop|TestStopBeforeFirstMessage' ./internal/movehost` 通过。重点竞态检查 `go test -race -count=1 -p 2 -run 'TestAudit|TestStopBeforeFirst|TestRunnerStop|TestMoveReceiverBridge|TestSettingsRestart|TestCommittedRestart|TestNarrowDevice|TestTokenFailure|TestReusePinnedClient' . ./internal/movehost ./internal/movesink ./internal/movesource` 四包通过。
- move_ui 下 `flutter build windows --no-pub` 缺少 Visual Studio 工具链。改用 `pwsh -File move_ui/build-portable.ps1 -Destination <临时新目录>` 离线构建通过。LITEPLAY_MOVE_BIN 指向打包后的宿主，`flutter analyze --no-pub`、`flutter test --no-pub -r expanded` 通过 18 项，含真实管道往返。解压后用临时 LocalAppData 启动宿主及管理器，确认发现文件生成、图形进程有响应，随后停止测试进程。未人工操作桌面。client 下 Flutter 测试通过 28 项，另通过 tool/buffer_check.dart 专项检查。
- 使用 GOOS=linux 和 GOARCH=arm64 执行 `go -C server build -trimpath -ldflags="-s -w" -o <临时文件> .`，再执行 `python -B deploy/linux/build-appliance.py <临时文件> <临时输出> 2001 --existing-key`。WSL 以 LITEPLAY_DIST 指定输出，运行 deploy/linux 下 test-host.py（7 项，含签名验证、损坏包拒绝及回退）、test-samba.py（17 项）、test-format.py（6 项，临时镜像）。前两组以 WSL root 运行模拟用例，普通用户首次运行不满足目录属主断言。WSL 报过 systemd 用户会话未启动，测试不依赖该会话。
- 用 `go test -c` 构建 Linux amd64 测试，在 WSL 执行 `-test.run '^TestMove(ReceiverBridge|PrivateDirectories|CopyEndToEnd)$'` 和完整 movesink 测试通过。先前出现一次 TestQuotaLedger SQLite I/O 错误，单独重跑 5 轮通过，另一次 TestCleanupTargetTamper 夹具超时，整包复跑通过。暂未确定偶发失败原因。
- 成品目录为用户 tmp 下 LitePlay-M20-2001。已检查签名包中的 ARM64 二进制与构建输入一致、Windows x64 压缩包的 15 个文件、CRC 和解压后的关键文件。构建 2001 的 SHA-256 为 cfb63bb474d335f882ecfa911f319436704e704ebec07c988158783b70843aad，Windows 包为 cbfefc85c9e33833292300432edaa0030b62f6bcab986f753fe5ec0c5b9f1f86。

### 未验收项和下一步

仅允许隔离测试。先在备用盘验证真实 ARM64 助手启动、只读播放器、旧客户端和绑定，再用“仅复制”核验内容、断网续传和播放优先。真实双账户、SCM 注销重启、第二个 SMB 客户端、拔盘换盘、断电注入、跨月额度、慢链路矩阵、大文件和长时播放待测。完成独立删除阻断验收前不要用真实原件做搬移。未执行阶段 F 或公司服务器变更。

## 2026-12-28　M20 构建 2002 与测试机迁移准备

基于本地 11d35b5。Windows x64、PowerShell 7.7.0、Go 1.26.12、Flutter 3.50.4、Dart 3.14.4、LLVM-MinGW 20261215、WSL Ubuntu amd64。测试只用临时目录、合成数据、回环 TLS 和隔离身份。用户希望最终迁到测试机。本轮只读检查了已指定的 ssh test 主机架构、资源、专用工具与 7099 监听情况。端口当时空闲，旧中转目录及配置仍存在，不代表外网可达。未读取其凭据，未连接 prod，未启动公网中转，未改任何线上服务、路由或防火墙。

### 实现

- Windows 增加目录翻页、可点面包屑、目标变更后重做预览、服务管理弹窗、换绑、未知结果逐项核对。后台有排队或活动任务时拒绝换绑，清理旧预览。界面仅在用户确认后发起服务变更，测试替换命令执行器，不安装真实服务。
- 常驻版同步中转和家庭服务两张公开证书的组合摘要。首次升级及后续换证原子撤销旧设备、待兑换绑定和目录引用，回退同样重新绑定。分块发送先等待接收端检查，超过额度暂停自动尝试并交由用户处理。账本读取失败、限额时月份回拨和预留异常均拒收。
- 候选中转位于独立目录，沿用 7099 和原协议，不含私钥、绑定材料或地址。新增候选专用停止命令，核实进程路径、身份和 PID，使用 pidfd，明确拒绝对原部署使用该命令。详见 [迁移与回退](docs/MOVE_MIGRATION.md)。

### 命令与结果

- 在 server 下设置 LITEPLAY_BROWSER_TEST=1、LITEPLAY_RELAY_DART=1，执行 `go test -count=1 -timeout=300s -p 1 ./...` 和 `go vet ./...` 通过。CGO_ENABLED=1、CC=clang 下 `go test -race -count=1 -p 2 -run 'TestAudit|TestStopBeforeFirst|TestRunnerStop|TestMoveReceiverBridge|TestSettingsRestart|TestCommittedRestart|TestNarrowDevice|TestTokenFailure|TestReusePinnedClient|TestMoveRelayMigration|TestMonthQuota' . ./internal/movehost ./internal/movesink ./internal/movesource` 通过。
- 在 server 下分别设置 LITEPLAY_MOVE_LARGE=1 运行 `go test -count=1 -timeout=18m -run '^TestMoveCopyLargeFile$' -v .`、LITEPLAY_MOVE_MATRIX=1 运行 `go test -count=1 -timeout=9m -run '^TestMoveLinkMatrix$' -v .`、LITEPLAY_MOVE_SOAK=90s 运行 `go test -count=1 -timeout=4m -run '^TestMoveCopySoak$' -v .`，全部通过。超过 4 GiB 的测试在分块预检调整前执行，12 组链路在调整后再次通过。进一步的长时测试可设置 LITEPLAY_MOVE_SOAK=8h 及 -timeout=9h。见[分组结果与限制](docs/MOVE_2002_CHECKS.md)。
- 使用 GOOS=linux、GOARCH=arm64/amd64 分别执行 `go -C server build -trimpath -ldflags="-s -w"` 构建树莓派程序及 ./cmd/liteplay-relay。使用 `python -B deploy/linux/build-appliance.py <ARM64程序> <临时目录> 2002 --existing-key` 生成安装器和签名包。WSL 中 LITEPLAY_DIST 指向该目录执行 test-host.py 通过 7 项，deploy/relay/test-candidate.py 通过 4 项。WSL 启动提示 systemd 用户会话失败，模拟测试不使用系统服务。执行 Linux amd64 测试二进制 `-test.run '^TestMove(ReceiverBridge|RelayMigration|CopyEndToEnd)$'` 及完整 movesink 测试均通过。
- Windows 运行 `pwsh -File move_ui/build-portable.ps1 -Destination <临时新目录>`，LITEPLAY_MOVE_BIN 指向便携包内宿主，move_ui 下 `flutter analyze --no-pub`、`flutter test --no-pub -r expanded` 最终 21 项通过。增加旧管道后备连接测试后首次误报拒绝访问，调整 Win32 错误函数解析时机，管道单测和完整测试复跑通过。解压后以临时用户目录验证后台发现和管理器进程响应；服务控制操作只运行了替身，没有安装系统服务。
- 成品在用户 tmp/LitePlay-M20-2002，复制后所有 SHA256SUMS 校验通过。树莓派包 407ff1a67caf33858760323b1a67f931e852ce80d36588c00627d31376a61569，Windows 包 987b5986ac70c5c063a3e25095ec551074092b7e2164a8cebe85e415e96ae21d，候选中转 9e8b948782c6c98719cde54babfe0a138d49a4a0fb30068f3b3b9b5eda7d17f9。

### 后续条件

尚需确认公司对测试机用途、按量出站费用及维护窗口的批准和原告警复核情况。保留原中转与旧绑定，先完成 Pi 备用盘仅复制、原客户端播放、双账户与 SCM、第二个 SMB 客户端、断电换盘、8 小时持续验证，再进行授权的在线中转演练和退回验证。真实源文件删除未通过最终验收。

## 2026-12-28 至 29 · M20 2003 测试中转上线，旧中转下线

### 实际状态

- 按用户指定切到 test，TCP 18083 同时承载播放与搬移，18093 验证可达后释放备用。7099 在 test 本地可监听，但公网电脑和手机无法连接，最初 TestBridge 未通过。公网端口改为从绑定读取，限制为 7099、18083、18093，旧绑定默认 7099。家庭加密直连仍固定 7099。树莓派、测速、管理页、安卓与 Windows 引擎同步更新。
- 使用 SSH 别名 test、prod 分别核验。测试机独立进程降权运行，启动目录沿用 2002 后缀。通过 `sha256sum -c SHA256SUMS`、`python3 -I -B start-relay.py status`、`ss -Hltpn` 及运行包清单对照。上线使用新凭据，本机私有目录已切换。无自启，主机重启后见[维护步骤](docs/MOVE_MIGRATION.md)。
- 按用户清理生产机的指示，先在本机私有目录保留经校验的旧凭据、二进制和启动器。核对 prod 上可执行文件、属主、PID、监听端口和清单，通过 pidfd 仅终止原 LitePlay 中转，逐项删除程序、配置、PID 和旧发布副本。复查原目录不存在、`pgrep -x liteplay-relay` 无进程且 TCP 7099 未监听。未修改 Docker、系统服务、路由或防火墙。
- Windows 电脑和 USB 手机用 curl 访问树莓派管理入口均无法解析主机名。树莓派尚未换绑，原远程入口已停用。未操作真实媒体、Samba、Windows 服务或手机安装。不要将线上临时夹具验收当成家庭实机验收。

### 验证和产物

- Windows x64、PowerShell、Go 1.26.12、CGO_ENABLED=0，server 下启用 LITEPLAY_BROWSER_TEST=1、LITEPLAY_RELAY_DART=1，`go test -count=1 -timeout=300s -p 1 ./...` 和 `go vet ./...` 通过。client 和 move_ui 分别执行 `flutter analyze --no-pub`、`flutter test --no-pub -r expanded`，28 和 21 项通过。后者连接解压验证过的新版宿主。
- 独立临时家庭端经 test 18083 验证 `TestBridge`。仅在真实家庭端尚未连接时设置 LITEPLAY_CANDIDATE_LINK 指向私密新绑定，启用 LITEPLAY_RELAY_DART=1，执行 `go -C server test -count=1 -timeout=150s -v -run '^(TestMoveRelayMigration|TestRemotePlayback)$' .` 通过。目录、跳读、进度、权限撤销、Dart 缓冲读取及 600000 字节合成复制校验通过，Windows 源样本保留。4 MiB 回环公网测速 5.65 Mbps，首字节 143 ms。用临时 Go -overlay 再运行 TestRemotePlayback，4 MiB 为 5.43 Mbps，168 ms，另经 USB 手机 adb shell curl 使用临时证书和测试令牌验证 Range 206 及 4 字节内容，未使用用户影片。
- Linux ARM64 和 amd64、Windows x64 分别执行 `go -C server build -trimpath -ldflags="-s -w"`，用 `python -B deploy/linux/build-appliance.py <ARM64程序> <临时输出> 2003 --existing-key` 签名。WSL Linux amd64 执行 `python3 -B deploy/linux/test-host.py` 7 项、`python3 -B deploy/relay/test-candidate.py` 4 项、Go 测试程序 `-test.run '^TestMove(ReceiverBridge|RelayMigration|CopyEndToEnd)$'` 与完整 movesink 通过。WSL 报 systemd 用户会话启动失败，未影响这些测试。
- `pwsh -File client/build-android.ps1` 生成 0.8.4+15，aapt、apksigner 检查通过。用户 tmp/LitePlay-M20-2003 包含升级包、全新安装器、APK、Windows x64 便携包、Linux x64 中转包和说明。验证压缩包、架构、签名包内程序与构建输出一致。用 `adb push` 同步至手机 Download/LitePlay-M20-2003，`sha256sum -c SHA256SUMS` 和清单本身哈希均通过。凭据未随包分发。

### 下一步

在家庭网络上传 2003 签名升级包，导入私密新绑定。手机覆盖安装 0.8.4，在家庭 Wi-Fi 重新同步，分别验证直连与流量播放、拖动和续播。Windows 需重新兑换新授权，先用临时样本仅复制。另待实机备用盘、第二个 SMB 客户端、服务账户、断电换盘与长时并发验证。实际出站费用和公司云控制台告警未核实。

## 2026-12-29 · M20 2004 简化管理中心与 Windows 电脑配对

### 本次交付

- 首页、媒体库、视频搬移、设备、设置五个入口。原 #remote 等地址保留。搬移页按实际状态引导挂载、共享和中转配置，快速开启对原本无额度的设置采用每月 10 GB，原来已开启的配置不会自动修改。原共享范围相同时也能手动重新应用。测速和低频操作折叠，文件绑定保留。
- Windows 主程序从同目录 relay-address.txt 读取公网端点，只存地址。点击显示配对码后，使用 TLS 1.3 连接导出的 8 位核对码。待批准连接至多 4 个，最长 12 小时，断线失效。公网请求无法输入号码批准其他设备。仅家庭管理会话可审批，接收端核对范围、版本和可写状态。批准时复用一次性授权，后台自动兑换，Windows 持久化待核对状态，确认家庭指纹前无法使用设备令牌读取目录或发起传输。默认仅复制。
- 用户 tmp/LitePlay-M20-2004 已有签名升级包、Windows 便携 ZIP 和解压目录、先读说明和浏览器预览。APK 和公网中转无需改动。Windows 包为此环境预填中转地址，请勿公开发布。未将公网地址、私钥、绑定文件或样本提交到项目。只向 USB 手机 Download/LitePlay-M20-2004 同步树莓派升级包和先读说明。

### 运行和验证

- Windows x64，PowerShell，Go 1.26.12，CGO_ENABLED=0。server 中设置 LITEPLAY_BROWSER_TEST=1、LITEPLAY_RELAY_DART=1，运行 `go test -count=1 -timeout=350s -p 1 ./...`、`go vet ./...`，全部通过。配对回归 TestMovePairCode 使用临时卷、内存管道、真实本地 TLS 中转和接收助手帧协议，覆盖心跳、错误码、未登录、重复审批、自动兑换、待核对状态跨重载、错误指纹拒绝和确认后浏览。浏览器测试使用隔离夹具，成功审批的界面步骤模拟在线及审批响应，实际审批和授权通过 Go 集成测试验证。Chrome 320、375、768、1280 宽度通过。早期构建使用了错误的端口校验函数，已更正。第一次浏览器测试重复折叠诊断面板导致超时，修正后通过。
- `pwsh -File move_ui/build-portable.ps1 -Destination <临时新目录>` 构建 Windows x64，move_ui 中执行 `flutter analyze --no-pub` 无问题，指定 LITEPLAY_MOVE_BIN 后 `flutter test --no-pub -r expanded` 通过 22 项，含本机命名管道和新配对界面。未安装或修改系统服务。
- GOOS=linux GOARCH=arm64 执行 `go -C server build -trimpath -ldflags="-s -w" -o <临时程序> .`，`python -B deploy/linux/build-appliance.py <临时程序> <临时目录> 2004 --existing-key`。检查签名包的构建号、架构及内嵌程序一致性，ZIP 完整性与解压逐文件哈希通过。执行 `adb push` 和 `adb shell sha256sum` 与本机比对通过。LPU SHA256 0591f740747e4d579566a3595b6aa5bed2b0621d53a9d93c43a7b3b07e3d5514，Windows ZIP 7ba78bfcc7d5d668c2a04ca1f88d9b5a57ec98647796ed3e9fca21f89361ffad。

### 待实机验证

电脑上 curl 仍无法解析 pi-server.local。未升级用户的树莓派，未通过在线中转接入第二个家庭端。下一步在家上传 2004，核实中转在线，实测公司电脑与家庭网络跨网配对、长时间等待及休眠断线恢复，先用临时小样本仅复制。未验证真实源文件删除、持续 12 小时等待、实机换盘和并发播放。

## 2026-12-29 · Windows 单文件版 0.2.0.2005

- 启动入口为用户 tmp 下的 LitePlayMove.exe。内嵌 Flutter 资源和当前中转公网地址，无绑定令牌或用户配置。界面与 Go 传输引擎共用进程，沿用普通用户配置，首次运行在当前用户应用数据目录中准备界面缓存。关闭到托盘，重复启动时恢复原窗口，退出时确认并调用原 Runner.Stop。未设置自启、安装服务或调整用户任务。原分体构建保留为 -Split。管理中心源代码更新了启动提示，已部署的 2004 网页仍可能提到旧脚本，使用新版 EXE 即可。
- Windows x64，PowerShell，Go 1.26.12，Flutter 和 LLVM-MinGW。执行 `pwsh -File move_ui/build-portable.ps1 -Destination <临时新目录> -RelayAddressFile <外部公网端点文件>`。首轮 C++ 窗口类与 Win32 MoveWindow 同名，重命名后编译通过。构建后检查产品名称、版本和单文件输出。实际交付 24369664 字节，复制前后 SHA256 均为 F8B1B1ACF647F821E8703C304F3BE1BD1F97A8F9F67CB6B8F899BB2300BE8102。
- `go -C server test -count=1 ./internal/movehost ./cmd/liteplay-move`、`go -C server vet ./cmd/liteplay-move`、生成的桌面模块 `go vet .` 通过。在 move_ui 下执行 `flutter analyze --no-pub`，指定 LITEPLAY_MOVE_BIN 指向临时构建的宿主并运行 `flutter test --no-pub -r expanded`，全部 23 项通过。
- 临时 Python/Win32 冒烟脚本仅使用隔离的 LOCALAPPDATA 和新进程。第一次测试强制隐藏窗口导致可见性等待超时，修正启动显示参数后验证正常。最终 EXE 检查首屏和品牌图标、宿主 PID 与窗口进程一致、命名管道 hello 与配对状态、关闭后仍可响应、重复启动恢复以及退出确认后返回 0。未使用用户媒体文件或连接真实家庭端。下一步在已升级 2004 的家庭端验证真实配对、托盘后台长传和断网恢复。

## 2026-12-29 · 整理各端发布文件

- 根目录 `releases/` 按 Windows、Android、RaspberryPi、Relay 分放已发布的单文件搬移应用 0.2.0.2005、手机电视通用 APK 0.8.4+15、树莓派 2004 全新安装脚本和升级包、2003 批次的 Linux x64 中转压缩包。附使用说明和 SHA256SUMS。仅本地保存，已加入 .gitignore。未复制私有配置或绑定文件。
- Windows x64、PowerShell 7，使用 `Copy-Item`、`Get-FileHash` 比对五个文件与原发布哈希，`aapt dump badging`、`apksigner verify --verbose` 检查 APK 版本、架构与签名。`python -B -` 复核清单、安装器内嵌包与 LPU 逐字节相同、升级签名和 ARM64 架构、中转包内文件及校验值。`git check-ignore -v` 确认忽略目录。全部通过。本轮未重新编译或部署，下一步仍待跨网配对与后台长传实测。

## 2026-12-29 · 各端打包默认更新 releases

- Windows x64、PowerShell 7、Python 3.15、Go 1.26.12、Flutter 和 LLVM-MinGW。运行 `python build.py` 成功发布 Windows 搬移单文件版、Android 0.8.4、树莓派 2005 安装器及签名升级包、Linux x64 中转。原 2004 升级包已替换。中转地址文件保存在当前用户项目外目录。`go version -m` 不显示本次链接地址，改为在两版 EXE 中对照本机地址字节，均匹配。未将地址和密钥纳入 Git。
- `pwsh -NoProfile -File client/build-android.ps1` 独立构建及签名检查通过，Gradle 仍有弃用提示。`python build.py player` 生成 Windows 本机播放器 ZIP，验证压缩完整性、主程序、运行库、AOT 与本次构建一致。用 Python hashlib 核验六份产物、tarfile 检查中转包内清单与权限。目录中只管理已知包名。通过 `git check-ignore -v` 确认 releases 和 .workbuddy 已忽略。
- `python -B deploy/test-publish.py -v` 临时目录 4 项通过，覆盖同名替换、旧版本清理、跨端隔离、无效产物及模拟清单替换失败时回退。`python build.py pi --number 2005` 按预期拒绝重复构建号。旧手动启动脚本用临时模拟 ELF 连续发布两次通过。WSL Ubuntu 下 `bash -n client/build-macos.sh` 通过。普通用户运行离线安装测试时模拟目录的所有者不满足安装器检查，WSL 另报用户 systemd 会话启动失败。改用 WSL root 在临时目录运行 `LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py` 全部 7 项通过，未修改系统服务。
- 本轮没有网络部署、手机同步或真实媒体播放。macOS 仅验证脚本语法。下一步在可信家庭网络验证网页六位码配对和播放，树莓派跨网搬移仍待实机测试。Windows 原生播放器当前只连接本机 8080，网页和 Windows 播放器尚未适配远程中转。

## 2026-12-29 · Windows 合并应用 0.9.0.2006 和树莓派 2006

- `desktop/` 引用已有播放器和搬移组件。单个窗口切换媒体库、视频搬移，沿用原普通用户传输记录和管道。Windows 播放凭据独立使用当前用户 DPAPI 保存。打包入口 `python build.py windows` 和兼容别名 player 均发布 LitePlay.exe，清理旧搬移 EXE 和播放器 ZIP。开发用 -Split 保留独立调试目录。
- 可在家用六位码配对，获取远程配置后优先 TLS 直连，离家使用已有中转。2006 家庭端还支持异地 Windows 电脑发起等待，独立播放码只可由已登录的家庭管理页批准，核对家庭指纹后才可读凭据。播放设备可在设备页撤销，未共用搬移授权。中转无需更改。
- Windows x64、PowerShell 7、Go 1.26.12、Flutter、LLVM-MinGW。设置 `LITEPLAY_BROWSER_TEST=1`、`LITEPLAY_RELAY_DART=1`，运行 `go -C server test -count=1 -p 1 -timeout=350s ./...` 和 `go -C server vet ./...` 通过。TestDesktopPlaybackPair 用临时数据库和本机 TLS 中转，覆盖未登录、错码、重复审批、只读目录访问、管理接口隔离。Dart 回环测试覆盖直连与中转视频 Range。Windows 临时模块 `go test -mod=mod -count=1 -v .` 通过 TestPlaybackReview，覆盖密文、重启待核对、指纹错误、确认和忘记。
- `python build.py pi --number 2006` 构建并使用原密钥签名，WSL Ubuntu root 在隔离环境运行 `LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py` 通过 7 项，WSL 的 systemd 用户会话启动警告未影响测试。未安装服务或改动任何线上主机，未同步设备。
- `python -B deploy/test-publish.py -v` 通过 4 项。desktop 中 `dart analyze` 无问题，`flutter test --no-pub -r expanded` 通过 3 项。首次地址断言同时匹配输入和占位文字，改用不同的测试地址后通过。move_ui 指定临时构建的 LITEPLAY_MOVE_BIN 后同命令通过 23 项。
- client 中 `flutter test --no-pub -r expanded` 通过 29 项。修正新增测试的括号风格后 `flutter analyze --no-pub` 和单独的托盘隐藏测试复验通过。`python build.py windows` 生成 46,218,240 字节的 LitePlay.exe，SHA256 为 cf68e2e5a32ab104f8468ff767d68e8bef5dbb0064a575b08cceff8ecb14ff88。用 `Get-FileHash` 比对最终五个文件与 SHA256SUMS，全部通过。
- 本机用临时目录、隔离的 LOCALAPPDATA、FFmpeg testsrc2 的 30 秒 H.264 MKV、回环服务和临时 Python/Win32 自动化检查发行版。校正测试点击坐标与请求超时后发现仅依靠窗口生命周期事件无法可靠暂停。增加托盘隐藏原生消息并重新构建。最终实测切换搬移页与媒体库、渲染画面、保存播放进度、托盘隐藏后进度保持 7582 毫秒、管道仍响应、恢复窗口和退出均正常。未停止用户已运行的旧版搬移进程。
- 下一步在家庭端上传 2006，验证真正跨公司和家庭网络的配对、长时间等待、拖动和并发搬移。只在本机验证了原生解码与本地 TLS 中转，未在用户树莓派或公网环境实测。

## 2026-12-30 · Windows 0.9.1.2007 容量显示和文件检查

- 修正容量单位多进一档的问题，保留 Windows 的 1024 进位习惯。剩余空间、批次、进度和确认窗口共用此格式。原始字节数、文件、任务记录和传输协议不变。
- 「预览清单」改为「检查文件」。明确提示本地读取和计算校验值时尚未上传。空间不足或只读时显示原因并禁用传输按钮。检查完成仍需手动提交，搬移保留二次确认。
- Windows x64、PowerShell 7、Go 1.26.12、Flutter。执行 `go -C server test -count=1 ./internal/movehost` 通过。将 `go -C server build -o $env:LITEPLAY_MOVE_BIN ./cmd/liteplay-move` 输出到临时目录，在 move_ui 和 desktop 分别运行 `flutter test --no-pub -r expanded` 通过 26 和 3 项。move_ui 的 `flutter analyze --no-pub` 无问题。首次 desktop 测试写缓存遇到磁盘空间不足（112），可用空间恢复后重跑通过。
- `pwsh -NoProfile -File move_ui/build-portable.ps1 -DartOnly` 复用已有原生窗口 DLL，重建界面、Go 宿主和单文件发行包。`python -B deploy/test-publish.py` 通过 4 项。核对 Windows 版本资源、用 Get-FileHash 逐项检查 SHA256SUMS 的 5 个文件，通过。Windows SHA256 为 `313dd8f74a9715806f84481429fdbe898ba50c826604bf1f8b3ed00fbc5c837c`。
- 未操作正在运行的用户客户端、树莓派或真实片源。下一步实机核对既有任务大小和盘上剩余空间，再用临时副本验证大文件检查提示和仅复制。

## 2026-12-30 · Windows 0.9.2.2008 搬移断点恢复

- 通过现有客户端的只读事件、任务状态和本机清理账本排查。旧版连续确认 734 个 512 KiB 块后约 15 秒报参数错误，随后接收端已取消，原件仍在且未执行删除。与接收端 15 秒读超时吻合，无法仅凭事件确定具体网络故障。未重试、取消或清理真实任务。
- 在临时目录用合成数据和本机 TLS 复现。旧接收端将分块正文截断误报为 HTTP 400 INVALID。Windows 仅在上传块时兼容该响应，回查接收端已落盘位置、复核源文件、按退避间隔重试，同一位置最多重试 3 次。临时状态查询失败也有限重试。持续拒绝时保留任务，404 不重试。取消得到接收端确认后持久化，重复取消或继续已取消任务会同步终态，不再入队。接收端源码将短读单独映射为可重试响应，尚未更新树莓派发行包，现有家庭端可直接用新版 Windows。
- Windows x64、PowerShell 7、Go 1.26.12。修复前 `go -C server test -count=1 -run '^TestMoveInterruptedChunk$' -v .` 重现截断和旧端报错。修复后 `go -C server test -count=1 -run '^TestMove(ReceiverBridge|InterruptedChunk)$' -v .` 通过，覆盖助手转发、首次断点查询失败、重复拒绝上限、文件哈希和实际流量结算。`go -C server vet ./internal/movehost ./internal/movesource ./internal/movesink .` 通过。
- 首次打包替换文件遇到 WinError 5。最终用 `pwsh -NoProfile -File move_ui/build-portable.ps1 -DartOnly -Destination $out -RelayAddressFile $relay` 在临时目录构建，再用 `python -B deploy/publish.py windows "$out/LitePlay.exe"` 发布。核对版本、内置中转地址和全部 5 项 SHA256SUMS。Windows EXE 的 SHA256 为 `e14afc4bfc60fa3c5c34265e4bf0a31e0d12b0d195fc47a39dc3aaa47eb93541`。
- `go -C server test -count=1 -p 2 -timeout=300s ./internal/movehost ./internal/movesource ./internal/movesink .` 四个包通过。补充助手断流与状态查询故障用例后单独复测上述两个测试通过。`git diff --check` 通过。
- 待实机验证跨公网长时间搬移、短暂断网后自动恢复。只用可丢弃副本验证整批完成后的清理。未替换运行中的旧进程，未部署线上服务。

## 2026-12-30 · 树莓派 2009 搬移暂存回收

- 取消落库后回收本批未发布暂存。挂载校验就绪后，接收助手在启动时和每 10 分钟检查一次，覆盖旧版取消记录。传输中断按最后进度、失败按失败时间保留 7 天，重启不刷新时间。暂停、正在执行的校验和发布、待复核、已发布文件及保护副本不随暂存删除。清理前检查卷、目录、归属标记、清单和链接，无法确认则保留。
- 管理页「视频搬移 → 传输记录与清理」区分当前暂存和累计接收，按批次显示保留状态。只有失败或已取消的暂存提供手动清理。界面明确首次搬移授权，保留独立的播放和搬移权限，未变更已配对电脑的凭据。
- Windows x64、PowerShell 7、Go 1.26.12、Node 24 和 Chrome。首次所有权测试把卷离线模拟放在取消前，命令被挂载检查正确拒绝，改成已确认取消后再模拟离线。`go -C server test -count=1 -timeout=200s ./internal/movesink` 通过。临时稀疏文件模拟旧版 367 MiB 记录，验证启动回收、重复执行、7 天边界、断点续写、手动暂停、离线保护和硬链接保护。
- 复用本机 Playwright 的 NODE_PATH，设置 LITEPLAY_BROWSER_TEST=1 后执行 `go -C server test -count=1 -run '^TestHostBrowser$' -v -timeout=185s .` 通过。回环自签名证书有 TLS 握手提示，模拟旧记录的清理按钮、容量刷新和窄屏测试通过。`go -C server test -count=1 -timeout=270s -run 'Test(Move|HostBoundary|DesktopPlaybackPair)' .` 和 `go -C server vet ./internal/movesink .` 通过。
- `python -B build.py pi --number 2009` 用原密钥签名并发布到 releases/RaspberryPi。LitePlay-2009.lpu 为 7,212,154 字节，SHA256 为 `1dcdb2ea3e21e660e7d517ae73ebbf576955d5c2847fd1d60f47601bddd671e6`。核验发布目录 5 项 SHA256SUMS 和 `git diff --check` 通过。WSL Ubuntu 隔离环境运行 `LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py` 通过 7 项，WSL 提示 root 的 systemd 用户会话启动失败，未影响验证。
- 未操作用户树莓派、真实媒体盘或系统服务。下一步在管理中心上传 2009，待挂载和接收助手恢复后，查看原取消批次暂存是否清零，实机验证断网续传和暂停保留。

## 2026-12-30 · Windows 一次配对播放和传文件

- Windows 新电脑默认从同一条中转连接获取一个 8 位码。管理中心「视频搬移」明确批准两项权限后收起输入框。电脑核对一次指纹，再打开媒体库和搬移页。Windows 当前用户加密保存待核对记录及凭据，支持重启恢复。原有电脑保留已有授权和任务。单项授权可单独补齐，旧播放码和手机、电视不自动获得写入权限。完整撤销需在设备和视频搬移分别操作。
- Windows x64、PowerShell 7、Go 1.26.12、CGO_ENABLED=0、GOPROXY=off。执行 `go -C server test -count=1 -short -run 'Test(UnifiedDesktopPair|MovePairCode|DesktopPlaybackPair)$' -v .`、`go -C server test -p 2 -count=1 -short -timeout=260s ./internal/movehost ./internal/movesource .` 和 `go -C server vet ./internal/movehost .` 均通过。回环 TLS 模拟中转、接收助手和管理员，验证鉴权、旧码隔离、一次消费、错误指纹拒绝、播放令牌、授权目录和 51200 字节临时样本上传校验。
- 在项目外临时 Go 模块引用本地 server，复制 player_windows*.go 并模拟 bundledAddress，执行 `go test -mod=mod -count=1 -v .` 通过两项 Windows 凭据测试，覆盖 DPAPI、重启恢复、拒绝绑定及已有绑定保护。desktop 下执行 `flutter test --no-pub -r expanded` 通过 6 项，`dart analyze` 无问题。Node 24、Chrome 和本机 Playwright，设置 LITEPLAY_BROWSER_TEST=1 后执行 `go -C server test -count=1 -run '^TestHostBrowser$' -v -timeout=185s .` 通过。浏览器成功审批使用模拟响应，回环自签名证书有握手提示。
- `pwsh -NoProfile -File move_ui/build-portable.ps1 -DartOnly -Destination <临时目录> -RelayAddressFile <本机地址文件>` 复用未改动的原生视图 DLL，重建 Flutter 和 Go，检查文件版本及中转地址后用 `python -B deploy/publish.py windows <临时目录>/LitePlay.exe` 发布。Windows 0.9.3.2010 为 46233088 字节。执行 `python -B build.py pi --number 2010` 生成同签名安装包和 7210989 字节的 LitePlay-2010.lpu。SHA256SUMS 5 项和 `git diff --check` 通过。
- WSL Ubuntu 运行 `LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py` 通过 7 项。WSL 提示 root 的 systemd 用户会话启动失败，不影响隔离测试。本轮最终验证无失败项。未升级真实树莓派、替换正在运行的 Windows 客户端或调整中转服务。下一步在管理中心上传 2010，核实原取消批次暂存清零，并用新电脑实测一次配对、退出再开、局域网与异地播放和临时样本仅复制。

## 2026-12-30 · Windows 远程播放实机排查

- `git push origin refs/heads/main:refs/heads/main` 推送 15 个提交。用 `git ls-remote --heads origin refs/heads/main` 与本地 main 比对，均为 30d2716。
- Windows 运行的是 0.9.2.2008。PowerShell 用 `Get-Process LitePlay`、`netstat.exe -ano -p TCP` 和 `Get-CimInstance Win32_PerfFormattedData_GPUPerformanceCounters_GPUEngine` 采样，实际连接 18083，CPU 通常 1% 至 3%，可见视频硬解。用户确认卡顿时缓冲接近零。网卡总接收不可直接视作视频速率，独立 curl HEAD 探测未完成 TLS 握手，不纳入判断。
- 经 `ssh test` 只读执行 `ss -tinH state established '( sport = :18083 or sport = :18093 )'`，21 秒内 8 次采样。主连接从家庭端接收约 6.06 Mbps，发往客户端已确认约 6.04 Mbps，该发送连接没有新增重传。原画数据供给跟不上播放，未定位具体限速点。未修改服务、网络或客户端。下一步在停播时复测家庭端中转测速，对比同片局域网播放和远程缓冲，确认家庭上行、树莓派 Wi-Fi 和中转线路各自影响。
- 同日补测云端到本机。Windows PowerShell 通过 Python 子进程运行 `ssh -T -o Compression=no -o BatchMode=yes test`，核实为同一台 ECS，空闲出网约 0.42 Mbps。远端 Python 在内存生成 4 MiB 合成数据，以 16 Mbps 为目标发送。完整接收，首个 32 KiB 后计时约 2.05 秒，折合约 16.25 Mbps。仅证明该 SSH 路径当时能超过 6 Mbps，未测最大带宽，也未覆盖播放端口和家庭上行。无失败项，下一步在停止播放与搬移时比较管理页中转测速。

## 2026-12-30 · 树莓派 2011 空闲转码与 Windows、安卓清晰度选择

- 树莓派管理中心「设置 → 视频转码」可手动开启和暂停队列、扫描、重试、清理、设置分辨率和码率、查看进度和预计剩余时间。初始关闭，默认 1080p 总码率 4 Mbps。FFmpeg 缺失时可由管理员明确确认从系统软件源安装。先试 V4L2 H.264 编码，失败后尝试低优先级 libx264。播放或搬移上传让出资源，重启后恢复队列，未完成项从头编码。
- 媒体根目录保持只读。副本和队列按媒体库及卷存于系统盘应用数据目录，默认配额 48 GB，预留 12 GB 可用空间。完整扫描回收过期副本，播放复核源文件标识，独立 ETag 及 Range 防止混读。客户端从原片 HEAD 获取副本标识，远程优先副本、直连默认原画，手动切换沿用原片进度。副本仅第一条音轨，无字幕，低码率和 HDR 跳过。网页播放器不变。
- Windows x64、PowerShell 7、Go 1.26.12、CGO_ENABLED=0、GOPROXY=off、FFmpeg 9.0.1。执行 `go -C server test -p 2 -count=1 -short -timeout=360s ./...` 和 `go -C server vet .` 均通过。`go -C server test -count=1 -run '^TestRendition' -v -timeout=150s .` 通过，4 秒 1920×1080 临时合成片转为 H.264/AAC，约 2.02 MB，支持跳转解码。先前小尺寸样本也通过无放大检查。覆盖队列恢复、鉴权、低码率跳过、Range、陈旧标识拒绝、清理保护和原片删除回收。
- 以 GOOS=linux、GOARCH=amd64 运行 `go -C server test -c -o <临时文件> .`，经 WSL Ubuntu 的 `--exec` 运行 `-test.run '^TestRendition(LinuxPause|Queue)$'` 通过。初次 PowerShell 和 WSL 的参数转义导致错误，改用直接传参修复。Linux 测试用临时 sleep 进程实测播放、搬移、手动暂停和恢复。Node 与 Chrome 下通过 `node --check server/web/host/panel.js` 和设置 LITEPLAY_BROWSER_TEST=1 后的 `go -C server test -count=1 -run '^TestHostBrowser$' -v -timeout=185s .`。回环自签名证书有握手提示，桌面和窄屏管理页面测试通过。
- client、desktop 分别运行 `flutter test --no-pub -r expanded` 通过 31 项和 6 项。修复一处测试代码样式后 `dart analyze lib test` 和桌面 `dart analyze` 均无问题。Windows 首次构建发现 desktop/pubspec.lock 仍记录旧 client 版本，使用 `dart pub get --offline` 更新这项本地引用。执行 `pwsh -NoProfile -File move_ui/build-portable.ps1 -DartOnly -Destination <临时目录> -RelayAddressFile <本机地址文件>` 复用原生视图 DLL，重建 Go 和 Dart 后核对版本和中转地址，用 `python -B deploy/publish.py windows <临时目录>/LitePlay.exe` 发布 Windows 0.10.0.2011。
- `python -B build.py android` 发布 Android 0.9.0+16，Gradle 有未来版本弃用警告。`apksigner verify --verbose` 通过，`aapt dump badging` 确认两种 ARM 架构。`python -B build.py pi --number 2011` 生成签名升级包与安装器。WSL Ubuntu 运行 `LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py` 通过 8 项，含模拟安装授权，未实际调用 apt。WSL 的 systemd 用户会话警告未影响测试。用 Get-FileHash 验证 releases/SHA256SUMS 全部 5 项，git diff --check 通过。
- 无未解决的测试失败。未接入用户树莓派、使用用户片源、修改中转或安装到设备。下一步在真实 Pi 4B 上确认 ffmpeg/ffprobe 的 fd 输入、硬件编码器可用性、温度、速度及长片转码稳定性。用测试片实测 Windows 和安卓的原画切换、拖动、续播及跨网缓冲表现。

## 2026-12-30 · 2012 移动硬盘转码与 7 天回收站

- 在开启可写共享的受管主机上，接收助手校验挂载和私有目录归属，通过 Unix 套接字传递单个文件描述符。播放进程仍只读访问媒体根目录。副本、转码中的文件和回收站位于共享根的 `.lpmove-keep`，不可写时不回退到系统卡。系统盘只保留队列、数据库等应用数据。启用自动转码后迁移 2011 已完成的副本，回读校验并保存队列后再删除系统卡旧文件。
- 管理中心「设备」按设备和媒体卷显式授权。Windows、安卓在局域网和远程均需二次确认，按目录索引 ID 移入回收站，禁止覆盖和任意路径。管理中心「媒体库」恢复。启动及每 15 分钟复查满 7 天的记录，按文件身份、大小和修改时间复核，离线或不匹配时保留。恢复前保留原共享范围及原目录。
- Windows x64、PowerShell 7、Go 1.26.12（CGO_ENABLED=0、GOPROXY=off）执行 `go -C server test -p 2 -count=1 -short -timeout=360s ./...` 和 `go -C server vet .` 通过。最终调整剩余空间查询和授权状态后重跑 `go -C server test -count=1 -run '^TestRendition' -v -timeout=150s .` 通过。FFmpeg 9.0.1 使用 4 秒临时测试片生成 1080p H.264/AAC，另测迁移、离线、丢失副本回退。
- GOOS=linux GOARCH=amd64 下 `go -C server test -c -o <临时文件> .`，WSL Ubuntu 执行 `-test.v -test.run '^Test(RenditionLinuxPause|RenditionQueue|RenditionMigration|VaultLinux)$'` 四项通过。临时目录和模拟挂载探针，实际 Unix socketpair、文件描述符及重命名，测试权限、硬链接、恢复冲突、模拟 6 天和 8 天、离线与文件变动。WSL 的 systemd 用户会话警告未影响结果。
- `node --check server/web/host/panel.js` 通过。LITEPLAY_BROWSER_TEST=1 下用 Chrome 和 Playwright 执行 `go -C server test -count=1 -run '^TestHostBrowser$' -v -timeout=185s .`，覆盖删除授权开关、空回收站及转码设置。并行测试时一次等待登录页面 9 秒超时，单独重跑通过。回环自签名证书有 TLS 握手提示。
- client 和 desktop 目录 `flutter test --no-pub -r expanded` 分别通过 32 和 6 项。客户端 `dart analyze lib test` 和桌面端 `dart analyze` 通过。用 `pwsh -NoProfile -File move_ui/build-portable.ps1 -DartOnly -Destination <临时目录> -RelayAddressFile <本机地址文件>` 和 `python -B deploy/publish.py windows <临时目录>/LitePlay.exe` 发布，核对中转地址和版本 0.10.1.2012。用 `python -B build.py android` 发布 0.9.1+17，Gradle 有弃用提醒，`apksigner verify --verbose` 和 `aapt dump badging` 验证签名及两种 ARM 架构。
- `python -B build.py pi --number 2012` 发布安装器及升级包。WSL Ubuntu 运行 `LITEPLAY_DIST="$PWD/releases/RaspberryPi" python3 -B deploy/linux/test-host.py` 8 项通过。`Get-FileHash` 核对 releases/SHA256SUMS 全部 5 项通过，`git diff --check` 通过。没有部署到用户设备、触碰实际片源或变更中转。
- 下一步用临时样片在 Pi 4B 验证实际 ext4 / NTFS3 挂载权限、旧副本迁移及空间、重启和断盘恢复。实机验证 Windows / Android 的局域网和远程播放、删除与恢复，以及长片编码速度和温度。

## 2026-12-31 · 开发交接和部署文档

- 以 main 的 194a4f5 为程序基线。README 和 STATUS 顶部增加 [AI 交接指南](docs/AI_HANDOFF.md) 和 [部署指南](docs/DEPLOYMENT.md)，更新常驻版、中转和搬移文档中的旧包入口。这里只改文档，发行版本不变。
- Windows x64、PowerShell 7.7、Python 3.15.2、Go 1.26.12。执行 `python -B build.py --help`、`python -B deploy/test-publish.py`（4 项通过）、`node --check server/web/host/panel.js` 和 `go -C server test -count=1 -run '^Test(UnifiedDesktopPair|MovePairCode|DesktopPlaybackPair)$' -v .`（本机回环 3 项通过）。解析两份指南的 6 段 PowerShell 代码，按文档执行 Get-FileHash 核对本地清单 5 项通过，核对中转归档仅含程序、启动脚本和校验清单。
- 用临时 Python 脚本检查两份新指南、README、相关部署文档及本页顶部链接。首次发现 Windows 章节锚点大小写不一致，修正后 92 个本地链接及锚点复查通过。无未解决的检查失败。
- 未重新打包、安装、换绑、部署或操作线上服务器。下一步仍是上一节的 Pi 4B 实机验收。换构建机时先核实原发布私钥及 Android 签名证书，勿将凭据放入仓库。

## 2026-12-31 · 全新开发环境

- 在 README 和 AI 交接页加入[从零配置 Windows 开发环境](docs/DEPLOYMENT.md#全新开发环境)入口。按任务拆分后端、Flutter、构建机和正式发布所需条件。另补充[独立安装的签名说明](docs/RASPBERRY_PI.md#维护者打包)。本次只改文档。
- Windows x64、PowerShell 7.7、Go 1.26.12、Flutter 3.50.4、Dart 3.14.4、Python 3.15.2。在临时目录用 `git clone --no-hardlinks --single-branch --branch main` 从本机仓库克隆 9af44b5。沿用本机 SDK 与缓存，`GOPROXY=off` 下 `go -C server mod download`、`go -C server test -count=1 -run '^Test(CatalogScope|FoldersAndStream|LocalBoundary)$' -v .` 和单独的 TestRenditionMigration 通过。client、move_ui、desktop 依次执行 `dart pub get --offline --enforce-lockfile` 成功。client 和 desktop 分别运行 `flutter test --no-pub -r expanded` 通过 32 和 6 项。临时克隆工作区干净。
- 解析两份指南内 12 段 PowerShell 示例。按文档交叉编译 linux/arm64 并运行 `build-appliance.py` 的 `--unsigned` 模式，临时目录生成未签名负载和校验清单。未使用发布密钥，未修改正式发行包。自动审批拒绝了包含本地服务启停和临时目录清理的组合命令，未返回具体原因。用上述 Go 测试验证访问边界和目录读取，未手动验证 8080 试运行。
- 尚未在无缓存的全新 Windows 系统验证首次联网下载和完整原生打包，下一步在独立环境按指南核对这些步骤。未安装到设备或变更线上服务。
