# Stream Runner 需求文档

## 背景与目标

用纯 Go（gortmplib）把多路 RTMP 源流 remux 到目标地址，连接断开后自动重拉；运维侧支持 systemd、SIGHUP 热重载与可轮转的 slog 日志（对齐 kk-aiops `LOG_LEVEL` / `LOG_FORMAT`）。

### 非目标

- 不做转码 / 协议转换（仅 remux / packet copy）
- 不提供 HTTP 管理 API 或 Web UI（仅 `/metrics` 刮取面）
- 不内置 RTMP 服务端
- 不把 gortmplib 已按相同 PTS/DTS 并进下一帧的单独 SEI 再拆开
- 不把「队列有上限」写成 100～300 路已经压测过

## 用户与权限

- 典型以 root + systemd 运行（写 `/var/run`、`/var/log/stream-runner`、读 `/etc/stream-runner`）
- 无多用户鉴权面

## 功能需求

| 编号     | 需求            | 验收标准                                                                                                                                                                                                                                                                            |
| -------- | --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| FR-SR-01 | 多路流并发      | `streams.yml` 中多条 `id/src/dst` 各自独立 relay goroutine；**启动/热重载**按序 stagger（默认 500ms）再进首拉                                                                                                                                                                       |
| FR-SR-02 | 自动重连        | relay 退出后重拉；关 publish 后 **settle 5s** 再退避重推；全进程 **publish 握手间隔 ≥1s**（防重叠推流）；短跑失败退避 1s→30s；连续播放 ≥20s 后再断则 1s 重拉                                                                                                                        |
| FR-SR-03 | 配置热重载      | `SIGHUP` / `systemctl reload`：停删改、启新增、换 src/dst；坏配置不改现网 worker；新增/替换 worker 带 stagger                                                                                                                                                                       |
| FR-SR-04 | 日志            | 写 `stream.log`；`LOG_LEVEL`（默认 info）+ `LOG_FORMAT`（`text`\|`json`，默认 **text**，对齐 kkcore）；relay 错误/节奏告警带 stream id                                                                                                                                              |
| FR-SR-05 | 日志轮转        | 按**打开日**跨本地日历日归档为 `stream.log.YYYY-MM-DD.gz`（gzip）；默认保留 30 天；启动与每分钟检查；清理含 `.gz` 与旧明文归档                                                                                                                                                      |
| FR-SR-06 | 源节奏观测      | 用媒体 PTS 相对墙钟算 `behind_s` / 近似 `speed`；落后打 `source lagging`；慢握手异步打 `pull network`（不堵 remux）                                                                                                                                                                 |
| FR-SR-07 | systemd 打包    | deb/rpm 安装二进制、配置模板、unit；首次安装生成 `/etc` 配置且不覆盖已有                                                                                                                                                                                                            |
| FR-SR-08 | Prometheus 指标 | 默认 `METRICS_ADDR=:9108` 暴露 `/metrics`；空字符串关闭；含 `stream_up` / `relay_restarts_total` / `behind_seconds` / `publish_drops_total`（按 `stream_id`）及 Go/process collector；流删除时清 label                                                                              |
| FR-SR-09 | 参数集跟上源站  | 同一条拉流上出现与开连时不同的 H264 SPS/PPS：在原 publish 连接重写 AVC sequence header（带这一包的 DTS）并继续转发，不拆连接。只来了 SPS 或只来了 PPS 时，另一半沿用已锁存的那份。相同字节不写。H265 扩展头在库里写不出时间戳，仍拆掉重连。不另开连接。画面片里没有新参数集时不处理 |
| FR-SR-10 | 下游不堵上游    | 发布写在单独队列（最多 16 个包），读循环不等待 `Write`。队列满则丢掉后续音视频，直到下一张视频关键帧再写；被丢掉的包计入 `publish_drops_total`。sequence header 走同一队列；header 排不进去就拆掉重连。AV1/VP9 视作关键帧。退出时先关连接，再等写循环和 publish 侧读循环结束        |
| FR-SR-11 | 时间戳单调      | 视频 DTS 正常间隔原样透传（含 10s 以内的空隙）。回退，或向前跳过 10s：用同一偏移把后续音视频拉到上一个输出 DTS + 1ms，CTS（PTS−DTS）保持。音频不单独改钟。输出音视频 PTS 差超过 500ms 打日志，最多 10 秒一次。不丢帧去凑口型                                                        |
| FR-SR-12 | SEI 随访问单元  | 访问单元里的 SEI（NAL type 6）和画面一起复制再打包，不单独剥掉。时间戳相同的单独 SEI 仍由 gortmplib 并进下一帧，包边界不保证                                                                                                                                                        |

## 非功能需求

- Go 1.27+；**无**运行时外部二进制依赖（不依赖 ffmpeg）
- 配置路径默认 `/etc/stream-runner/streams.yml`；可用 `STREAM_RUNNER_CONFIG` / `STREAM_RUNNER_LOG_DIR` / `STREAM_RUNNER_PID` 覆盖
- 日志：`LOG_LEVEL` / `LOG_FORMAT`（与 kk-aiops 同名同义）；文件仍落 `STREAM_RUNNER_LOG_*`
- PID：`/var/run/stream-runner.pid`；Stop 取消 in-process relay（关 RTMP 连接）
- 指标：`METRICS_ADDR` 默认 `:9108`（空=关闭）；路径 `/metrics`；HTTP `ReadHeaderTimeout=5s`
- RTMP：拨号/握手/读写 deadline 默认 10s；URL 兼容 `rtmp://host/app/stream`（末段→stream key）与 `rtmp://host/app#stream`

## 架构概览

```
module github.com/kevin197011/stream-runner
cmd/stream-runner → internal/runner
  config load → AppState workers → gortmplib play→publish remux (+ PTS pace)
  slog text|json file + daily rotate by opened day (keep 30d)
  SIGHUP reload / SIGTERM stop
  HTTP /metrics (METRICS_ADDR, default :9108)
```

采纳：bluenviron/gortmplib `client-republish`（MIT）。放弃：ffmpeg `-c copy` 子进程（去系统依赖、单二进制）。

## 数据模型

`streams.yml`：

```yaml
streams:
  - id: string # unique
    src: string # RTMP URL
    dst: string # RTMP URL
```

## API 摘要

无对外 HTTP API。运维面：systemd + 信号 + 日志文件。

## 部署与运维

| 项     | 值                                                                                                   |
| ------ | ---------------------------------------------------------------------------------------------------- |
| 二进制 | `/usr/local/bin/stream-runner`                                                                       |
| 配置   | `/etc/stream-runner/streams.yml`                                                                     |
| 模板   | `/usr/share/stream-runner/streams.yml`                                                               |
| unit   | `/etc/systemd/system/stream-runner.service`                                                          |
| 日志   | `/var/log/stream-runner/stream.log`                                                                  |
| 打包   | GoReleaser（同 krun）：`v*` tag / workflow_dispatch → Release（tar.gz + deb/rpm）                    |
| 安装   | 根目录 `deploy.sh`：先 **stop** 再落包/解包、写配置、enable/**start 一次**；`--uninstall` 停服并卸包 |
| unit   | `systemd/stream-runner.service`（`RestartSec=10`；随 Release 打进 deb/rpm/tar.gz）                   |

## 安全与已知风险

- 以 root 跑服务；源/目标 URL 来自本地配置文件，需限制写权限
- 日志可能含源主机与 IP；勿把敏感推流密钥写进 id
- 极端厂商 RTMP 方言可能不如 ffmpeg 宽；遇到再补兼容或回退路径

## 测试验收清单

```bash
go test ./...
go build -o /tmp/stream-runner ./cmd/stream-runner
```

回归要点：配置加载（含重复 id）、worker 停后不再重启、PTS 落后告警、日志轮转后可写、URL 末段→stream key 规范化。

## 变更记录

| 版本  | 日期       | 说明                                                                                                                               |
| ----- | ---------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| —     | 2026-12-16 | FR-SR-10/11/12：发布写不堵读；DTS 回退或大跳拉回单调；AU 内 SEI 原样保留。发版 v1.0.11，FN 42.8 与米兰 41.5 各 20 路 `stream_up=1` |
| —     | 2026-12-16 | FR-SR-09：H264 参数集变了就在原连接重写 sequence header，不拆连接。H265 仍重连。发版 v1.0.10                                       |
| 1.0.9 | 2026-12-08 | 全局 publish 握手间隔 1s + 启动/热重载 stagger 500ms；deploy 先 stop 再单次 start；RestartSec=10                                   |
| 1.0.8 | 2026-12-08 | 重连前 `publishSettle` 统一 **5s**（原短跑 2s / 长跑 0.5s），降低 SRS DVR 空 `.tmp` 粘住                                           |
| 1.1.1 | 2026-11-29 | 日志对齐 kk-aiops；轮转/退避/握手超时/并行停流等可靠性修复                                                                         |
| 1.1.0 | 2026-11-23 | 原生 gortmplib remux，去掉 ffmpeg 运行时依赖；指标 `relay_restarts_total`                                                          |
| 1.0.0 | 2025       | 初版多路拉流、热重载、打包                                                                                                         |
| —     | 2026-11-11 | 代码布局改为 `cmd/` + `internal/runner`；配置与 unit 落盘到仓库                                                                    |
| —     | 2026-11-11 | 日志改为按日轮转，默认保留 30 天                                                                                                   |
| —     | 2026-11-11 | 构建基线升到 Go 1.27（当前稳定版 1.27.4）                                                                                          |
| —     | 2026-11-11 | 删除 `scripts/`；deb/rpm 仅由 GitHub Release 产出                                                                                  |
| —     | 2026-11-11 | 采用 GoReleaser（对齐 krun）                                                                                                       |
| —     | 2026-11-11 | `deploy.sh` 一键安装/卸载                                                                                                          |
| —     | 2026-11-11 | 修复 Release：不再 chmod 已删除的 packaging/；module 路径 github.com/kevin197011/stream-runner                                     |

## 开发进度记录

### 2026-12-16

- **做了什么**：FR-SR-10/11/12。发布写放进最多 16 个包的队列，读循环不再同步 `Write`。队列满就丢到下一张视频关键帧（这段音频也丢），`publish_drops_total` 计数。H264 sequence header 走同一队列，排不进则重连。视频 DTS 回退或向前跳过 10s 时，音视频共用一个偏移，输出落到上一包 + 1ms；10s 内的空隙原样。音视频 PTS 差超过 500ms 打日志，10 秒最多一次。访问单元里的 SEI 字节原样复制
- **决策**：不重连去修时间戳（重连会留下空切片）。不丢帧去对齐口型，只报警。不改 gortmplib，所以单独 SEI 仍可能被库并进下一帧。100～300 路没有压测，上限靠每路 16 个包，满了就丢。退出时先关 publish 连接，再等写循环和库里的 publish 读循环，避免 `Write` 卡死
- **验证**：`go test ./internal/runner/ -count=1` → 34 pass（`TestOutboundEnqueueDoesNotBlockWhenFull` / `TestOutboundKeyframeClearsSkip` / `TestMediaClockRepairsBackwardAndHugeJump` / `TestMediaClockKeepsSmallGapAndRateLimitsSkew` / `TestCloneAUKeepsSEIBytes`）
- **遗留**：已发版 `v1.0.11` 并部署 42.8 / 41.5。两机 `dpkg` 1.0.11、`active`、`stream_up=20`。H265 参数集变化仍重连。没有 300 路浸泡

- **做了什么**：FR-SR-09。同一条拉流上 H264 SPS/PPS 与开连时不同，就在原 publish 连接重写 AVC sequence header，然后继续推
- **决策**：跟 ffmpeg 换 extradata 一样，不另开连接、不拆本路（拆开会空出约 5 秒并可能留下空切片）。`Writer.Initialize` 会再起一个读循环，所以只 `Write` 一条 config。只来一半参数时另一半沿用已锁存的。相同字节不写。H265 扩展头在 gortmplib 里没有 DTS 字段，写出会把时间戳打成 0，所以 H265 仍重连。画面片里没有新参数集（E007 这种）不会自己好
- **调研**：ffmpeg `flvdec` 把新的 AVC sequence header 收成 `AV_PKT_DATA_NEW_EXTRADATA`，下一包交给 H.264 解码器换 SPS。不做第二路拉流
- **验证**：`go test ./internal/runner/ -count=1` → 29 pass（`TestApplyH264ParamsRewritesHeader` / `TestApplyH264ParamsKeepsLatchedHalf` / `TestH264ParamChanged` / `TestH265ParamChanged`）
- **遗留**：已发版 `v1.0.10` 并部署 42.8 / 41.5。两机 20 路 `stream_up=1`。FN E007 重启后 ffmpeg 错误行 0。之后同连接上新 SPS 当场重写

### 2026-12-08

- **做了什么**：缓解「断/推太猛、重叠 publish」：`waitPublishSlot`（≥1s）+ reload/boot `startDelay` stagger 500ms；`deploy.sh` 升级前 stop、升级后 start 一次；unit `RestartSec=10`（FR-SR-01/02/03）
- **决策**：不改 settle=5s；不引入健康检测/第二套信号；靠序列化握手与部署单次启停降 SRS 僵尸
- **验证**：`go test ./internal/runner/ -count=1`（含 `TestWaitPublishSlot*` / `TestWorkerStartDelay*`）
- **遗留**：发版 `v1.0.9` → 现网 42.8 / 41.5 部署；已粘死的 DVR session 仍需单次 restart 清

- **做了什么**：`publishSettleDuration=5s`（FR-SR-02）；FN `10.173.42.8` A012 源超时重连后 DVR 48B `.tmp` 粘住，人手 restart 可恢复
- **决策**：先拉长 settle；DVR stall 自动检测另开；不引入第二套健康信号
- **验证**：`go test ./internal/runner/ -count=1`（22 pass）
- **遗留**：发版 `v1.0.8` → 现网 42.8 / 41.5 `SR_VERSION=v1.0.8` deploy

### 2026-11-29

- **做了什么**：轮转归档自动 gzip → `stream.log.YYYY-MM-DD.gz`；purge 识别 `.gz` / 旧明文
- **决策**：stdlib `compress/gzip`；不引外部工具；轮转后删明文
- **验证**：`go test -race -count=1 ./internal/runner/ -run 'Log'`
- **遗留**：现网需发版后才生效

- **做了什么**：日志对齐 kk-aiops（`LOG_LEVEL`/`LOG_FORMAT`，默认 text）；按打开日轮转；健康长跑后退避先复位再 sleep；Dial/握手/写 deadline；`stream_up` 在 relaying 后置 1；pace probe 异步；并行 Stop；信号缓冲 4；`behind` 断流清零；metrics `ReadHeaderTimeout`
- **决策**：不引入 kkcore 依赖，只对齐 env 名与 slog text/json 默认；轮转以 openedDay 为准（mtime 会被持续写入刷成「今天」）
- **验证**：`go test -race -count=1 ./...`（18 pass）
- **遗留**：无

### 2026-11-23

- **做了什么**：冒烟修 pace：增量 behind、只用视频 PTS、负值归零；加 `STREAM_RUNNER_*` 路径覆盖；MediaMTX `live/src`→`live/dst` 通
- **决策**：路径 env 覆盖便于本机验收，默认仍 `/etc` `/var`
- **验证**：`go test ./...`；ffprobe dst → h264+aac；`stream_up=1`；`source pace` behind≈0 / speed≈1.0x
- **遗留**：无

- **做了什么**：FR 改原生 RTMP remux（gortmplib）；去掉 ffmpeg 检查/Depends/`deploy` 安装；PTS pace 替代 progress 管；指标改名 `stream_runner_relay_restarts_total`
- **决策**：采纳 gortmplib republish；`rtmp://host/app/stream` 末段归一化为 `#stream` 以对齐原 ffmpeg URL；放弃继续壳 ffmpeg（要单二进制、无系统依赖）
- **验证**：`go test ./...`；`go build ./cmd/stream-runner`
- **遗留**：现网奇怪 RTMP 方言若失败再补

### 2026-11-11

- **做了什么**：FR-SR-08 Prometheus 指标：`stream_runner_stream_up` / `stream_runner_ffmpeg_restarts_total` / `stream_runner_behind_seconds` + Go/process；`METRICS_ADDR` 默认 `:9108`，空关闭；删流时 `DeleteLabelValues`
- **决策**：对齐 client_golang 惯例；不另开管理 API；behind 复用 progress 管
- **验证**：`go test ./...`；`curl -s localhost:9108/metrics`（本地起服务时）
- **遗留**：无
