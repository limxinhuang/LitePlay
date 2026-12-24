# 交付顺序
1. M1 本机 Go 服务，范围请求、SQLite 进度与重启测试。见 FIRST_TASK.md。
2. M2 Flutter Windows 最小客户端，浏览目录、播放 MKV、保存续播、冲突处理。备选在可用的 Android 设备先验证。
3. M3 局域网配对、撤销与 Android 手机及电视 APK。测试遥控器、音轨字幕、跨设备接续。同步准备 Intel Mac 服务端试运行。
4. M4 iPad Safari，同源 Web，先实测兼容视频，再按需提供 HLS，验证跨端时间线。
5. M5 macOS 客户端、Intel Mac 服务端 launchd 示例、硬盘重连与长时间稳定性测试。区分编译环境和运行环境，核对系统版本。仅提供部署说明，不自动更改开机项。
