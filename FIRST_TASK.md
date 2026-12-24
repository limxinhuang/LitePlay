# M1 · 本地视频服务与断点续播
交付一个在 Windows 本地能复验的 Go 服务。先检查 go version、git、flutter doctor、ffmpeg 可用性，M1 只依赖 Go 和 SQLite 驱动。不要等待 Flutter。
1. 创建 server/ 模块，选择可兼容目标平台的 SQLite 驱动并固定依赖版本。实现在 server 目录用 go run . -media "D:\LitePlaySamples" -data "D:\LitePlayData" 启动，默认 127.0.0.1:8080。数据目录与媒体目录分离。媒体盘暂时离线时保留记录。
2. 实现 docs/API.md 的 M1 接口。按需列目录，复用 Go 的安全根目录访问和 http.ServeContent 或等效能力。按流读取，支持拖动，不把整个视频读入内存。禁止目录逃逸，涵盖符号链接和 Windows 目录联接。
3. 用临时测试文件、httptest 和临时数据库完成 docs/TESTING.md 的 M1 项。运行 gofmt、go test ./...、go vet ./...，构建本机程序。若可行另做 darwin/amd64 构建并记录目标系统要求。
4. 在 README.md 补充实际运行命令和可复制的 PowerShell 验收流程，自动取首个视频 ID，验证部分读取、进度保存、重启恢复。样本可以是模拟字节，明确不能证明可解码。更新 STATUS.md。M1 无需客户端、登录界面或转码。
