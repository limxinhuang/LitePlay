# M1 HTTP 接口
JSON 字段用 snake_case，时间统一毫秒。错误返回 error 字段，不返回绝对路径。
- GET /health 返回 status 与 media_available。
- GET /folders 根目录，子目录用 ?id=...。返回 items 数组，每项有 id、name、kind（folder 或 video），文件含 size_bytes。自然排序。仅接收服务端签发的稳定 ID。
- GET 或 HEAD /stream/{id} 支持 Range、Content-Length、Content-Range 和正确 MIME。未知 ID 返回 404，盘离线返回 503。
- PUT /progress/{id} 接收 position_ms、duration_ms、expected_revision。首次版本 0，原子更新后返回新记录。负数、越界、零时长拒绝，版本冲突返回 409 和当前记录。
- GET /progress/{id} 返回记录，已知视频无进度时返回位置和版本 0。
- GET /continue 返回 items，按更新时间倒序，含文件名、ID、位置、时长和版本。排除未开始和已完成项。
后续增加配对、清除进度、会话接管、搜索和 Web 兼容播放入口。
