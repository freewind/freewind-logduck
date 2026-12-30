# LogDuck

集中式日志与心跳接收器，单文件 Go 二进制内嵌前端与 OpenAPI 规范，内网免登录直连。

- 后端：Go + 纯 Go SQLite（`modernc.org/sqlite`，零 CGO，WAL 模式 + FTS5 全文索引）
- 前端：React + TypeScript + Tailwind + shadcn 风格组件，Vite 构建后 `go:embed` 进二进制
- 默认监听 `0.0.0.0:52740`，部署在软路由 `http://192.168.1.2:52740`（全路径放行所有 CORS）

## 配置

| 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-addr` | `LOGDUCK_ADDR` | `0.0.0.0:52740` | 监听地址 |
| `-db` | `LOGDUCK_DB` | `logduck.db` | SQLite 文件路径 |
| `-images-dir` | `LOGDUCK_IMAGES_DIR` | `<db所在目录>/images` | 图片附件存储目录 |
| `-retain-days` | `LOGDUCK_RETAIN_DAYS` | `14` | debug/info 日志保留天数 |
| `-retain-error-days` | `LOGDUCK_RETAIN_ERROR_DAYS` | `90` | warn/error 日志保留天数 |
| `-cleanup-interval` | `LOGDUCK_CLEANUP_INTERVAL` | `1h` | 后台清理间隔（Go duration 或秒数） |

启动时立即清理一次，之后按间隔在后台执行；过期判定使用服务端接收时间 `received_at`。

## 数据库

- `logs`：`id`、`app`、`version`、`platform`、`device_id`、`level`、`tag`、`message`、`stack`、`duration_ms`、`trace_id`、`extra`、`timestamp`、`received_at`；建立 `level`、`version`、`trace_id` 单列索引及 `(received_at, level)`、`(app, timestamp DESC, id DESC)`、`(app, level, timestamp DESC, id DESC)`、`(timestamp, level, app)`、`(app, version, level, timestamp)` 复合索引。
- `logs_fts`：FTS5 虚表，索引 `message`、`stack`、`extra`，由触发器随 `logs` 增删同步。
- `log_images`：`id`、`log_id`、`storage_path`、`mime_type`、`size_bytes`、`created_at`；图片文件按 `YYYY-MM/<id>.<ext>` 存于 `-images-dir`（默认 `<db所在目录>/images`），随日志删除或过期清理同步删盘，未绑定的孤儿图片 1 小时后自动清理。
- `settings`：`key`、`value`；保存清理策略（`retain_info_days`、`retain_error_days`、`cleanup_interval_minutes`），网页端修改后立即生效并持久化。
- `heartbeats`：以 `(app, instance_id)` 为主键，UPSERT 保存最新快照；查询时按 `last_seen_at` 与 `interval_sec` 动态计算 `online`（`<= 1.5x`）、`stale`（`1.5x ~ 3x`）、`offline`（`> 3x`）。

## HTTP API

完整规范见 `GET /openapi.yaml` 与 `GET /openapi.json`，页面文档在 `/docs`。

- `GET /api/health`：轻量健康检查（只做 DB `SELECT 1` 探测，返回版本、运行时长、写错计数，不扫日志表）
- `GET /api/settings`、`PUT /api/settings`、`POST /api/cleanup`：查询/修改日志清理周期与保留天数、立即执行一次清理，查看图片目录与空间
- `POST /api/images`：上传图片附件（`multipart/form-data` 字段 `file`，支持 png/jpeg/webp/gif，最大 10MB），后端用 `ffmpeg` 等比缩放到长宽 ≤ 1080px 并转为有损 WebP（q=80，GIF 保留动画），返回 `{id, url, mime_type, size_bytes}`
- `GET /api/images/{id}`：读取图片附件
- `POST /api/logs`：单条对象或数组批量写入（可选 `images: [id]` 绑定已上传图片，最多 10 张），返回 `{"inserted": n}`
- `GET /api/logs`：按 `app`、`version`、`platform`、`device_id`、`level`（阈值）、`tag`、`trace_id`、`q`、`from`、`to`、`min_duration_ms`、`has_images`、`sort`（`time_desc | duration_desc`）、`limit`、`offset` 查询
- `DELETE /api/logs/{id}`、`DELETE /api/logs`（按条件批量删，至少一个条件）
- `POST /api/heartbeat`、`GET /api/heartbeats`（`app`、`status`、`health` 筛选）、`DELETE /api/heartbeats/{app}/{instanceId}`
- `GET /api/overview`：按应用聚合在线实例数、1h/24h 的 error/warn 计数、最新版本及最新版本 24h 报错数与最近一条报错
- `GET /api/stats`：按 `(app, version, tag, message)` 聚合最近 N 小时调用次数、报错/警告数、平均与最大耗时
- `GET /api/meta`：`apps`、`versions`、`platforms`、`tags`

## 本地开发

```bash
# 前端开发（Vite 代理 /api 到本机 52740）
cd web && pnpm install && pnpm dev

# 构建前端并嵌入二进制
cd web && pnpm build
go build -o logduck .
./logduck -addr 127.0.0.1:52740 -db ./data/logduck.db
```

## 交叉编译与部署

```bash
cd web && pnpm build && cd ..
GOOS=linux GOARCH=amd64 go build -o logduck-linux-amd64 .
```

软路由部署目录 `/home/freewind/logduck/`（根分区空间紧张，二进制与数据都放在 `/home`），systemd 单元 `logduck.service`：

```ini
[Unit]
Description=LogDuck log and heartbeat receiver
After=network-online.target
Wants=network-online.target

[Service]
User=freewind
WorkingDirectory=/home/freewind/logduck
Environment=LOGDUCK_ADDR=0.0.0.0:52740
Environment=LOGDUCK_DB=/home/freewind/logduck/data/logduck.db
ExecStart=/home/freewind/logduck/logduck
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```
