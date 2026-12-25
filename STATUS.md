# 开发交接
M1 至 M4 代码已交付。M3 Android 手机、电视及 M4 iPad Safari 的实机验收由用户后续进行。默认只监听本机。下一个开发里程碑为 M5。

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
