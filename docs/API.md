# M1 HTTP 接口
JSON 字段用 snake_case，时间统一毫秒。错误返回 error 字段，不返回绝对路径。
- GET /health 返回 status 与 media_available。macOS 挂载点不可用、macOS 或 Linux 外接卷 UUID 校验失败时，服务保持在线并返回 media_available=false。媒体目录和已知文件的取流请求返回 503，既有进度查询及写入仍可用。
- GET /folders 根目录，子目录用 ?id=...。返回 items 数组，每项有 id、name、kind（folder 或 video），文件含 size_bytes。自然排序。仅接收服务端签发的稳定 ID。
- GET 或 HEAD /stream/{id} 支持 Range、Content-Length、Content-Range 和正确 MIME。未知 ID 返回 404，盘离线返回 503。
- PUT /progress/{id} 接收 position_ms、duration_ms、expected_revision。首次版本 0，原子更新后返回新记录。负数、越界、零时长拒绝，版本冲突返回 409 和当前记录。
- GET /progress/{id} 返回记录，已知视频无进度时返回位置和版本 0。
- GET /continue 返回 items，按更新时间倒序，含文件名、ID、位置、时长和版本。排除未开始和已完成项。
清除进度、会话接管和搜索留待后续阶段。

## M3 局域网入口

本机 `127.0.0.1:8080` 保留免配对入口，只接受本机 Host，拒绝跨来源浏览器请求。额外的私有 IPv4 监听器独立执行以下规则。

- 通过服务端标准输入执行 `pair`，生成 6 位数字码。有效期 120 秒，生成新码覆盖旧码，成功兑换一次即失效。连续试错 5 次后需生成新码。
- `POST /pair` 只接受 JSON 请求体，字段为字符串 `code` 和 `name`。保留配对码前导零，设备名限 1 至 32 个可打印字符。成功返回 HTTP 201 以及 `device_id` 和 `token`。错误、过期或重复兑换返回 401，超过次数返回 429，格式不符返回 400。
- 原生客户端的其余请求都在 `Authorization` 请求头中使用 `Bearer <token>`，包括健康检查、目录、进度读写、继续观看、HEAD 和所有 Range 请求。缺失或已撤销的凭据返回 401。不要把凭据放入 URL、诊断输出或日志。
- `devices` 列出有效设备和配对时间，`revoke 编号` 撤销对应设备。管理命令默认从服务端终端读取。Linux 显式使用 `-lan` 和 `-control` 时改为同用户本机 `liteplay ctl` 子命令。撤销后新请求会被拒绝，已打开的流在后续写入时停止，客户端缓冲区可能仍有内容。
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

## M7 至 M10 管理中心

`/admin/` 提供嵌入的管理页。回环和局域网入口都校验 Host、来源和独立的管理会话。管理 API 前缀为 `/admin/api/`，要求 `X-LitePlay: 1`，拒绝 URL 查询参数。POST 还要求同源 Origin 和 JSON 请求体，无参数时传 `{}`。仅适用于可信主机和家庭网络，HTTP 没有加密。

| 方法与相对路径 | 行为 |
| --- | --- |
| POST login | 传八位字符串 code。服务终端的 admin 或 Linux 的 ctl admin 生成管理码，两分钟有效，五次错误需重发。成功返回 204，发放 HttpOnly、SameSite=Strict、Path=/admin 的 liteplay_admin Cookie。单会话仅存内存摘要，最长 24 小时 |
| POST logout | 立即失效，清除管理 Cookie，不影响播放凭据 |
| GET overview | 当前库有效设备、局域网地址、系统架构、运行秒数、卷校验开关和工具可发现性。last_seen 为本次进程内最近授权请求的毫秒时间，0 表示尚无请求 |
| GET storage | 媒体卷可用时返回所在文件系统的总字节数、空闲字节数、共享可用性 shared 和失效目录列表 missing。总量为 0 表示无法读取容量。卷校验失败时只返回 available=false |
| GET live | system 提供 cpu 百分比、memory 和 available 字节数、temperature 摄氏度、load 一分钟负载和 throttled 位标志。playback 含 active 设备编号数组（最近 15 秒取流或上报进度，本机为 0）、bytes_per_second 近 5 秒均速和 history 近 30 秒按秒发送字节数 |
| POST smart | 按需检查已验证的 Linux 媒体卷。返回 status 及可用的 temperature、hours、reallocated、pending。若有 snapshot 则是本机快照的毫秒时间戳。并发检查返回 409 |
| GET library | 共享目录数组 directories、是否禁止整根共享 shared_only、单目录模式的 directory（多目录模式为空字符串）与内存统计 scan，不访问媒体卷。scan.status 为空表示未统计，其他值为 running、done、stopped、offline。完成后提供 count、bytes、skipped、finished 毫秒时间戳及 folders、formats 分组 |
| POST browse | 传 directory，使用相对启动媒体根的路径，分隔符为 /，根为点号。返回 directory 和直接子目录名数组 folders |
| POST select | 传 directory，保存本库共享范围，清空旧范围统计。成功 204，统计中返回 409。跨范围的旧 ID 返回 404。选中目录失效时 /health 的 media_available 为 false，根目录列表请求返回 503 |
| POST sources | 传 `{"directories":["movies","收藏/演唱会"]}` 原子替换多目录清单，成功 204。空数组停止全部共享，缺失、重复、根路径、父子重叠或非法路径返回 400。新增目录不存在返回 404。扫描中返回 409。管理页保存后另外提交 POST scan |
| POST scan、POST stop-scan | 开始统计返回 202，重复开始返回 409。请求停止返回 200。均返回与 GET library 相同的结构，异步停止后再查状态 |
| POST pair | 局域网启用后生成六位播放配对码，返回 code、generation、ttl。替换此前任意渠道签发的播放码 |
| GET pair | 当前代号 generation、是否有效 active、是否兑换成功 paired，不返回配对码 |
| POST cancel | 提交 generation 作废对应的播放配对码，不影响之后生成的新码 |
| POST rename | 提交 id 和 name，仅允许本库有效设备，沿用配对名称限制 |
| POST revoke | 提交 id，复用终端的撤销逻辑 |

除登录外均需管理 Cookie，播放器凭据无法用于管理。管理会话不会被当作局域网播放凭据。所有管理响应禁止缓存。

多目录模式下 `GET /folders` 返回所选文件夹入口，即使只有一个。重名时以相对路径区分。部分离线仅列可用入口，全部失效返回 503，主动清空时返回空列表。所有播放和进度请求都按当前范围过滤。启动参数 `-shared-only` 禁止通过 select 共享根目录。

整盘模式使用 `-whole-volume -volume-uuid UUID`，与 `-shared-only` 互斥。GET library 的 whole_volume 为 true，播放器从根目录开始。启动自动扫描一次，保留手动扫描和停止扫描。POST browse、select 和 sources 在该模式下均返回 403。模式只在本次运行生效。
