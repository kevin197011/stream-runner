# Stream Runner

一个用于管理和转发 RTMP 流的 Go 语言服务，支持多路流并发处理、自动重连、日志捕获和配置热重载。

## 功能特性

- 多路 RTMP remux（纯 Go gortmplib，无 ffmpeg）
- 自动重连：短失败 1s→30s 退避；连续播放 ≥20s 后再断则 1s 重拉
- H264/H265：等首个随机访问帧再转发；连续非法 NAL 头则断流重拉（防黑屏坏码流）
- 重连前 settle 5s；全进程 publish 握手间隔 ≥1s；启动/热重载按流 stagger 500ms
- 升级 `deploy.sh` 先 stop 再单次 start（避免 systemd 双启风暴）
- SIGHUP / `systemctl reload` 热重载配置
- 服务日志按日轮转（默认 text，`LOG_FORMAT=json` 可选；保留 30 天）
- systemd 打包（deb/rpm）+ PID 管理
- Prometheus `/metrics`（默认 `:9108`，`METRICS_ADDR=` 关闭；含 `bitstream_faults_total`）

## 系统要求

- Linux 系统（推荐）
- Go 1.27 或更高版本（用于构建）
- systemd（用于服务管理，可选）
- 无运行时外部二进制依赖

## 安装 / 卸载

Linux 一键（从 GitHub Release 拉 deb/rpm，失败再落 tar.gz）：

```bash
# 安装或覆盖升级
curl -fsSL https://raw.githubusercontent.com/kevin197011/stream-runner/main/deploy.sh | sudo bash

# 指定版本
SR_VERSION=v1.0.0 curl -fsSL https://raw.githubusercontent.com/kevin197011/stream-runner/main/deploy.sh | sudo bash

# 卸载（保留 /etc/stream-runner/streams.yml）
curl -fsSL https://raw.githubusercontent.com/kevin197011/stream-runner/main/deploy.sh | sudo bash -s -- --uninstall
```

本地仓库：

```bash
sudo ./deploy.sh
sudo ./deploy.sh --uninstall
```

编辑配置后热加载：

```bash
sudo nano /etc/stream-runner/streams.yml
sudo systemctl reload stream-runner
sudo systemctl status stream-runner
```

发版：`rake push` / `ruby push.rb` 在提交成功后自动打 semver tag 并推送 → GoReleaser 上传 deb/rpm/tar.gz。  
只要推代码不发版：`SKIP_TAG=1 rake push`。升 minor/major：`KK_GIT_BUMP=minor rake push`。

### 本地开发

```bash
git clone https://github.com/kevin197011/stream-runner.git
cd stream-runner
go mod tidy
go build -o stream-runner ./cmd/stream-runner
```

## 配置说明

配置文件位于 `/etc/stream-runner/streams.yml`，格式如下：

```yaml
streams:
  - id: stream-1
    src: rtmp://source-server.com/live/stream1
    dst: rtmp://127.0.0.1:1936/live/stream1
  - id: stream-2
    src: rtmp://source-server.com/live/stream2
    dst: rtmp://127.0.0.1:1936/live/stream2
```

### 配置项说明

- `id`: 流的唯一标识符
- `src`: 源 RTMP 流地址
- `dst`: 目标 RTMP 流地址

## 使用方法

### 直接运行

```bash
# 确保配置文件存在
sudo mkdir -p /etc/stream-runner
sudo cp config/streams.yml /etc/stream-runner/

# 运行服务
sudo ./stream-runner
```

### 服务管理

```bash
# 启动服务
sudo systemctl start stream-runner

# 停止服务
sudo systemctl stop stream-runner

# 重启服务
sudo systemctl restart stream-runner

# 查看状态
sudo systemctl status stream-runner

# 查看日志
sudo journalctl -u stream-runner -f
```

## 配置热重载

服务支持通过 SIGHUP 信号动态重载配置，无需重启：

```bash
# 重载配置
sudo systemctl reload stream-runner

# 或使用 kill 命令
sudo kill -HUP $(cat /var/run/stream-runner.pid)
```

重载时会：

- 停止已删除的流
- 启动新增的流
- 更新配置变更的流

## 日志管理

### 日志位置

- 主日志文件：`/var/log/stream-runner/stream.log`
- 轮转日志：`/var/log/stream-runner/stream.log.YYYY-MM-DD.gz`（gzip，默认保留 30 天）

### 日志格式

对齐 kk-aiops / kkcore：`LOG_LEVEL`（默认 `info`）、`LOG_FORMAT`（`text` \| `json`，默认 **text**）。写入 `/var/log/stream-runner/stream.log`。systemd 下也可用 `journalctl -u stream-runner -f`。

拉流成功后，每 10 秒记一条源节奏。`behind_s` 是墙上时间比媒体 PTS 多出的秒数；≥3s 或采样间隙 >20s 记 `source lagging`。`speed` 为该窗口媒体/墙钟近似倍速。

拉流路径探测（`src_host` / `dial_ms` 等）在独立 goroutine：慢握手或失败记 `pull network`，不堵 remux。relay 退出时再探一次写在 `relay exited` 上。

### 日志轮转

- 按**打开日**跨本地日历日：归档为 `stream.log.YYYY-MM-DD.gz` 并重新打开（不依赖 mtime）
- 默认保留最近 30 天（`LogKeepDays`）；过期 `.gz` / 旧明文一并删
- 每分钟检查；启动时也会检查并清理过期文件

## 信号处理

服务支持以下信号：

- `SIGHUP`: 重载配置文件
- `SIGINT` / `SIGTERM`: 优雅关闭服务，停止所有流

## 进程管理

- PID 文件：`/var/run/stream-runner.pid`
- Stop / reload 通过取消 in-process relay（关闭 RTMP 连接）

## 故障排查

### 查看服务状态

```bash
# 查看服务状态
sudo systemctl status stream-runner

# 查看详细日志
sudo tail -f /var/log/stream-runner/stream.log
```

### 常见问题

1. **流无法启动**
   - 检查源地址是否可访问
   - 检查目标地址是否正确
   - 查看日志文件获取详细错误信息

2. **配置重载失败**
   - 检查配置文件格式是否正确
   - 查看日志文件获取错误详情

3. **日志磁盘占用**
   - 按日轮转后会自动删掉超过保留天数的文件
   - 修改 `LogKeepDays` 调整保留天数

## 监控（Prometheus）

默认监听 `:9108`，路径 `/metrics`：

```bash
curl -s http://127.0.0.1:9108/metrics | grep stream_runner_
```

| 指标                                 | 类型    | 说明                               |
| ------------------------------------ | ------- | ---------------------------------- |
| `stream_runner_stream_up`            | gauge   | 该流 relay 是否在跑（`stream_id`） |
| `stream_runner_relay_restarts_total` | counter | relay 退出并进入重试的次数         |
| `stream_runner_behind_seconds`       | gauge   | 媒体时钟落后墙钟的秒数             |

路径覆盖（本机调试）：`STREAM_RUNNER_CONFIG`、`STREAM_RUNNER_LOG_DIR`、`STREAM_RUNNER_LOG_FILE`、`STREAM_RUNNER_PID`。

环境变量：`LOG_LEVEL`、`LOG_FORMAT`、`METRICS_ADDR`（默认 `:9108`；空字符串关闭）。另含 Go / process collector。

Prometheus scrape 示例：

```yaml
scrape_configs:
  - job_name: stream-runner
    static_configs:
      - targets: ["127.0.0.1:9108"]
```

## 开发

### 项目结构

```
stream-runner/
├── cmd/stream-runner/
├── internal/runner/         # 含 Prometheus metrics
├── go.mod                 # github.com/kevin197011/stream-runner
├── config/streams.yml
├── systemd/stream-runner.service
├── deploy.sh                  # 安装 / 卸载（含配置与 systemd）
├── .goreleaser.yaml
├── .github/workflows/release.yml
├── docs/REQUIREMENTS.md
└── README.md
```

详细需求见 [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md)。

### 构建 / 发布

```bash
go build -o stream-runner ./cmd/stream-runner

# 本地试跑 GoReleaser（不上传）
goreleaser release --snapshot --clean

# 正式发版
git tag -a v1.0.1 -m "Release v1.0.1"
git push origin v1.0.1
```

## 许可证

MIT License

Copyright (c) 2026 kk

## 贡献

欢迎提交 Issue 和 Pull Request。
