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

本机 `127.0.0.1:8080` 保留免配对入口，只接受本机 Host，拒绝跨来源浏览器请求。额外的私有 IPv4 监听器独立执行以下规则。

- 通过服务端标准输入执行 `pair`，生成 6 位数字码。有效期 120 秒，生成新码覆盖旧码，成功兑换一次即失效。连续试错 5 次后需生成新码。
- `POST /pair` 只接受 JSON 请求体，字段为字符串 `code` 和 `name`。保留配对码前导零，设备名限 1 至 32 个可打印字符。成功返回 HTTP 201 以及 `device_id` 和 `token`。错误、过期或重复兑换返回 401，超过次数返回 429，格式不符返回 400。
- 原生客户端的其余请求都在 `Authorization` 请求头中使用 `Bearer <token>`，包括健康检查、目录、进度读写、继续观看、HEAD 和所有 Range 请求。缺失或已撤销的凭据返回 401。不要把凭据放入 URL、诊断输出或日志。
- `devices` 列出有效设备和配对时间，`revoke 编号` 撤销对应设备。管理命令只在服务端终端接受。新请求会被拒绝，已打开的流在后续写入时停止，客户端缓冲区可能仍有内容。
- 局域网连接为明文 HTTP，网络中的其他参与者可能看到或重放请求。只在自己控制的可信家庭网络中使用，禁止公网转发。

## M4 浏览器会话与兼容播放

同一监听器提供网页与 API。两个入口都验证 Host，浏览器携带 Origin 时必须与当前 HTTP 来源完全匹配。拒绝跨来源资源请求，不开放 CORS。网页不引用外部脚本、字体或服务。

- `GET /`、`/app.js`、`/app.css`、`/icon.svg` 只提供嵌入的静态资源，不含媒体数据。局域网未配对时可以加载配对页面。
- `POST /web/pair` 使用与原生端相同的单次码和 JSON 结构，返回 201 和设备编号。服务设置只属于当前主机的 `liteplay_device` Cookie，HttpOnly、SameSite=Strict，浏览器保留 30 天。此期限不等于服务端撤销，设备失去控制时必须执行 `revoke`。HTTP Cookie 不隔离同一 IP 的不同端口，仅适用于可信主机和网络。
- `POST /web/forget` 清除本浏览器 Cookie，返回 204。两种网页 POST 和基于 Cookie 的进度 PUT 均要求匹配的 Origin 及 `X-LitePlay: 1`。本机回环 API 仍供原生客户端免配对访问。
- `GET /play/{id}` 返回 mode（direct、hls 或 unsupported）、原片 duration_ms、video、audio、subtitles 和可选的 message、folder_id。轨道名称来自媒体文件，作为纯文本展示。仅在请求播放时探测。
- `GET /hls/{id}/{audio}/index.m3u8` 返回完整 VOD 时间线。audio 为从零开始的音轨数组下标，-1 表示关闭音频。相对路径 `{n}.mp4` 为该段初始化数据，`{n}.m4s` 为媒体分片。各段独立复用，以 EXT-X-DISCONTINUITY 标记时间戳重置。进度仍取播放器在完整点播列表中的位置，无需叠加分片起点。
- `GET /sub/{id}/{n}.vtt` 转换指定下标的内嵌文本字幕。兼容输出支持 HEAD 和 Range。列表、分片、字幕请求与原片取流共享授权和文件身份校验。无效媒体 ID 返回 404，媒体盘离线返回 503，无法转换或超出输出限额返回 422，兼容请求超时返回 504。
- 进度与原生端共用同一 SQLite 记录及版本检查。网页只在本地存储两个播放偏好，凭据不写入脚本存储或 URL。
