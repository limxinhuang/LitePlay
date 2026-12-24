# M1 HTTP 接口
JSON 字段用 snake_case，时间统一毫秒。错误返回 error 字段，不返回绝对路径。
- GET /health 返回 status 与 media_available。
- GET /folders 根目录，子目录用 ?id=...。返回 items 数组，每项有 id、name、kind（folder 或 video），文件含 size_bytes。自然排序。仅接收服务端签发的稳定 ID。
- GET 或 HEAD /stream/{id} 支持 Range、Content-Length、Content-Range 和正确 MIME。未知 ID 返回 404，盘离线返回 503。
- PUT /progress/{id} 接收 position_ms、duration_ms、expected_revision。首次版本 0，原子更新后返回新记录。负数、越界、零时长拒绝，版本冲突返回 409 和当前记录。
- GET /progress/{id} 返回记录，已知视频无进度时返回位置和版本 0。
- GET /continue 返回 items，按更新时间倒序，含文件名、ID、位置、时长和版本。排除未开始和已完成项。
后续增加清除进度、会话接管、搜索和 Web 兼容播放入口。

## M3 局域网入口

本机 `127.0.0.1:8080` 保留免配对入口，只接受本机 Host，拒绝带 Origin 的跨来源浏览器请求。额外的私有 IPv4 监听器独立执行以下规则。

- 通过服务端标准输入执行 `pair`，生成 6 位数字码。有效期 120 秒，生成新码覆盖旧码，成功兑换一次即失效。连续试错 5 次后需生成新码。
- `POST /pair` 只接受 JSON 请求体，字段为字符串 `code` 和 `name`。保留配对码前导零，设备名限 1 至 32 个可打印字符。成功返回 HTTP 201 以及 `device_id` 和 `token`。错误、过期或重复兑换返回 401，超过次数返回 429，格式不符返回 400。
- 其余请求都在 `Authorization` 请求头中使用 `Bearer <token>`，包括健康检查、目录、进度读写、继续观看、HEAD 和所有 Range 请求。缺失或已撤销的凭据返回 401。不要把凭据放入 URL、诊断输出或日志。
- `devices` 列出有效设备和配对时间，`revoke 编号` 撤销对应设备。管理命令只在服务端终端接受。新请求会被拒绝，已打开的流在后续写入时停止，客户端缓冲区可能仍有内容。
- 局域网连接为明文 HTTP，网络中的其他参与者可能看到或重放请求。只在自己控制的可信家庭网络中使用，禁止公网转发。
