# 架构
server/ 用 Go、SQLite，按需读目录。状态和有限缓存放 SSD。服务端与桌面客户端独立部署。client/ 用 Flutter，抽象播放器接口，原生端先验证 media_kit，浏览器用 HTML video。共享目录、历史和播放控制逻辑。Web 静态资源可嵌入服务端，同源访问。
局域网阶段以手动地址为基础，mDNS 可选。设备配对码一次有效、短时限、限制尝试频率，生成可撤销随机凭据。浏览器同源会话，保护进度写入与流请求，避免令牌出现在 URL。明文 HTTP 仅限可信网络，说明隐私限制。无自动公网映射。

## M5 桌面端与服务生命周期

macOS 使用 Flutter 宿主和 media_kit 播放原片。HTTP 客户端默认访问回环地址，切换局域网时沿用 M3 的独立设备凭据。服务端不依赖 Flutter 进程。部署目标为 Intel macOS 12.x，桌面构建机另需 Xcode、Flutter 及 CocoaPods。

回环和局域网监听器共用退出信号。Ctrl+C 或 SIGTERM 触发两个监听器停止接受新连接，最多等待 5 秒让在途请求完成，然后关闭连接及数据库。用户可自行选用 [LaunchAgent 示例](../deploy/macos/dev.liteplay.server.plist)。无终端的后台任务不提供新的管理入口。需要配对或撤销时按 [部署说明](MACOS.md) 暂停后台任务，使用前台终端。

macOS 对 /Volumes 下的打开目录句柄执行挂载点检查。可选的卷 UUID 校验只调用本机 diskutil 和 plutil，限时 2 秒。按文件系统身份缓存成功结果至多 3 秒。媒体盘离线、错卷和未挂载的占位目录统一按不可用处理。使用不同的挂载路径会改变库标识。

## M6 树莓派

Linux 指定卷 UUID 时，每次打开媒体根都将目录句柄的设备号与 udev 的块设备号比较。服务不挂载磁盘，也不在空闲时轮询。可选后台管理使用抽象 Unix 套接字，两端用 SO_PEERCRED 核对有效用户 ID，退出自动释放。详见 [树莓派指南](RASPBERRY_PI.md)。
