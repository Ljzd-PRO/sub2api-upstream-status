# Sub2API 上游账号模型偏移检测

独立的 Go 服务。它通过专用 Sub2API 分组和 Key 向指定账号发送文本挑战，从管理用量日志核实实际命中的账号，再用 Dubias SDK 评分。SQLite 保存每次检测与复测。状态面板能通过公开只读 API 查看按账号、模型组织的结果。[Dubias SDK](https://lm.ikale.io/docs/sdk/)

## 部署前准备

本服务以官方 Sub2API v0.2.27 标准模式为首个兼容基线。

1. 在 Sub2API 中创建一个空的专用检测分组。启用分组并关闭普通 fallback 和无效请求 fallback。服务在空组时可以切换平台，使用同一个分组测试不同平台的账号。
2. 为该分组签发一把专用网关 Key，记录分组 ID 和 Key ID。使用能按目标模型结算的独立测试用户，保留所需余额。保持分组只供这把 Key 使用，避免其他业务流量进入检测路径。
3. 准备管理 API Key。它需要能列出目标账号、读取分组和专用 Key、按请求 ID 查询用量，以及修改专组平台和暂时绑定目标账号。限制权限后，先用 `validate` 和隔离环境验证读写能力。v0.2.27 的受限管理 Key 会用同一条授权规则检查账号所属组和要修改的目标组，配置时需要覆盖待检账号及专组。[分组平台切换测试](https://github.com/Wei-Shaw/sub2api/blob/v0.2.27/backend/internal/service/admin_group_platform_cache_test.go) · [管理 API 分组授权](https://github.com/Wei-Shaw/sub2api/blob/v0.2.27/backend/internal/pkg/adminaccess/policy.go)

一个 Sub2API 实例对应一个执行服务和专用分组。业务管理员或其他自动化要修改待检账号的分组关系时，先使用下节的暂停命令。此版本管理 API 按集合更新成员关系，缺少条件写入参数。未经协调的同账号并行改组可能发生覆盖。服务每次以最新集合计算专组增删，并通过回读识别可观测的异常。

账号入组后，`sub2api.routeSettle` 为网关调度缓存留出同步时间。默认等待 2 秒，基线版本的缓存出箱轮询默认为 1 秒。若宿主拉长了 `gateway.scheduling.outbox_poll_interval_seconds`，相应增加该等待时间，再验证连续两次换组后的首条检测。[Sub2API 调度默认值](https://github.com/Wei-Shaw/sub2api/blob/v0.2.27/backend/internal/config/config.go#L2677)

### 构建和启动

使用 Docker Engine 和 Docker Compose 2.30 或更新版本。从本目录创建部署文件。

```sh
mkdir -p runtime/data
cp -n config.example.yaml runtime/config.yaml
touch runtime/runtime.env
chmod 644 runtime/config.yaml
chmod 600 runtime/runtime.env
sudo chown 65532:65532 runtime/data
```

按 [配置示例](config.example.yaml) 修改 `runtime/config.yaml`。Compose 以 UID/GID 65532 运行，挂载的配置需要可读，`runtime/data` 需要可写。将凭据写入 `runtime/runtime.env`，用实际值替换占位值。

```dotenv
SUB2API_ADMIN_KEY=replace_with_admin_key
SUB2API_PROBE_KEY=replace_with_dedicated_gateway_key
```

已挂载容器密钥文件时，可在环境文件设置相应的 `SUB2API_ADMIN_KEY_FILE` 和 `SUB2API_PROBE_KEY_FILE` 路径。密钥文件需要对容器的运行 UID 可读。

```sh
docker compose config --quiet
docker compose build
docker compose run --rm monitor validate -offline -config /etc/model-monitor/config.yaml
docker compose run --rm monitor validate -config /etc/model-monitor/config.yaml
docker compose run --rm monitor plan -config /etc/model-monitor/config.yaml
docker compose up -d
docker compose ps
curl -fsS http://127.0.0.1:8090/healthz
```

镜像默认面向 `linux/amd64`。在 ARM 宿主进行原生开发时可为每次 Compose 调用设置 `MODEL_MONITOR_PLATFORM=linux/arm64`。Compose 默认映射到宿主机回环地址，可用 `MODEL_MONITOR_PORT` 改宿主机端口。容器继续监听 8090。

正式发布只在现有 TLS 反向代理转发 `/public/v1/*`。例如 Caddy 可以在相应站点配置中加入下面的处理器。

```caddy
handle /public/v1/* {
    reverse_proxy 127.0.0.1:8090
}
```

## 目标、时间和参考库

- `accounts.ids` 适合固定账号。动态选择可以按 `platforms`、`types`、`groupIds` 配置，再用 `excludeIds` 排除账号。先运行 `plan` 检查实际会匹配的实例 ID、账号 ID、模型及计划时间。
- `requestedModel` 是发给网关的模型名。`expectedModels` 是允许匹配的 Dubias 参考模型 ID。请求名有意转发到其他模型时，把被认可的目标写入该集合。模型协议可配置为 `responses`、`chat_completions`、`messages` 或 `gemini`。
- 每个任务在 `schedule.interval` 和五字段 `schedule.cron` 中选一个。`jitter` 将执行时间在计划时刻后随机推迟。配置以 `timezone` 为准。例如 `"0 3 * * *"` 配 `20m` 时，任务在每天 03:00 至 03:20 之间到期。
- 在 `jobs[].models[]` 中设置 `interval: 2h` 可让该模型按固定间隔调度，并沿用任务的 `jitter`。模型间隔至少为 1 分钟，且须大于继承的 `jitter`。已保存的下一轮按原到期时间进入调度，从该轮推进起采用新间隔。
- `dispatch.randomizeAccounts` 默认开启，从已到期且可派发的账号中随机选择，再执行该账号最早到期的任务。等待达到 15 分钟或配置的最大跨账号间隔（取较大值）时，按最早到期时间优先派发。每个检测目标保留最早的待执行常规任务，重叠的周期合并处理。设为 `false` 后按到期时间排序。检测完成后，切换到另一个账号须等待随机间隔，默认 `accountGapMin: 5m`、`accountGapMax: 15m`。调度器用已完成轮次计算间隔，重启后沿用同一个等待终点。两个间隔均设为 `0s` 可取消跨账号等待。
- `dispatch.skipUnusedAccounts` 默认开启。首次检测完成后，每次定期检测先按账号查看 Sub2API 用量记录。自该账号和模型上次完整采样结束以来，若没有用户用量，记录一次跳过并继续按原计划检查。检测专组或专用 Key 产生的用量不计入。任意模型的用户用量均可触发该账号的常规检测。自动复测照常运行，用量接口不可用时照常采样。
- 每轮最多发出三次生成请求。疑似偏移时，系统会安排独立复测，再发三次。每日请求上限已移除，旧配置中的 `dailyRequestLimit` 会被忽略。
- 默认从 Dubias 取参考包并保存在 `/data/reference`。部署离线参考包时，挂载其目录并配置 `reference.directory`。可以另外用 `reference.digest` 固定摘要。历史轮次携带实际评分使用的参考版本。

账号类型由 Sub2API 识别，认证与代理配置保留在 Sub2API。可调度、可生成文本且能核实用量归属的账号可进入评分。停用或纯媒体目标会记录本次检测结果和原因。

## 暂停、清场和备份

批量改组、调整检测 Key 或替换专组之前，先暂停派单并等待在途检测清场。状态面板仍可读取历史。维护完成后重新核对专组、Key 和账号配置，再恢复调度。

```sh
docker compose exec monitor model-monitor pause-and-drain -config /etc/model-monitor/config.yaml
docker compose exec monitor model-monitor validate -config /etc/model-monitor/config.yaml
docker compose exec monitor model-monitor resume -config /etc/model-monitor/config.yaml
```

清场出错时，先查看服务日志、专组实际成员和触发恢复的账号。若组内出现服务操作记录之外的成员，核实其来源后再处理。进程异常退出后，服务会在恢复调度前处理已记下的未完成操作。

备份使用 CLI 取得一致的 SQLite 快照。使用每次不同的文件名，并将备份存到受控位置。快照可能包含私有挑战材料和队列状态。

```sh
docker compose exec monitor model-monitor backup -config /etc/model-monitor/config.yaml -file /data/monitor-backup.sqlite
```

恢复演练使用独立的配置、Sub2API 实例和空数据目录。配置中的 `storage.path` 指向新目标文件，`-file` 指向已有备份。还原命令会保护已有目标文件。启动前核对备份中的待办任务和专组操作记录，再在隔离环境检查历史、最新状态与任务恢复。

```sh
model-monitor restore -config /path/to/restore.yaml -file /path/to/monitor-backup.sqlite
```

## 公开 API

在 `public.accountIds` 指定允许公开的账号，`aliases` 可为它们设置公开名称。`hideModels` 隐藏指定请求模型。若由浏览器跨域直接读取，`allowedOrigins` 可指定面板的来源。面板服务端请求不需要 CORS。

| 路径 | 内容 |
|---|---|
| `GET /public/v1/accounts` | 批量账号和各模型的最近尝试和最近取得排名的轮次，支持 `accountId` 和 `model` |
| `GET /public/v1/accounts/{accountId}` | 单账号的最近尝试及最近取得排名的轮次 |
| `GET /public/v1/accounts/{accountId}/history` | 按模型、时间范围和游标读取历次检测 |
| `GET /public/v1/runs/{runId}` | 查询一轮的公开证据和复测关系 |

面板按实例、数字 `accountId` 和 `requestedModel` 关联。公开接口只读已存记录。每轮提供数字 `outcomeCode`、可选数字 `reasonCode`，以及模型候选、家族、评分、采样数、参考库版本、时间和复测关联。HTTP 错误提供数字 `code` 和英文 `message`。接入方用原始记录实现自己的判断规则及展示文案。服务内部根据连续采样安排自动复测。[OpenAPI 接口契约](openapi.yaml) · [Dubias 对排名的说明](https://lm.ikale.io/docs/sdk/)

账号状态中的 `models[].requestedEffort` 对应当前检测目标配置的 `effort`。配置为空时使用上游默认值，响应省略该字段。

评分记录在覆盖情况明确时返回 `expectedModelsCovered`。值为 `false` 表示参考库缺少该轮配置的预期模型，候选排名仍可单独展示。

## 验收记录

2026-12-12（北京时间），在本地隔离 Docker 环境运行官方 Sub2API `v0.2.27`、模拟文本上游和 `linux/amd64` 检测服务镜像。两个 OpenAI API Key 账号依次进入同一个检测分组。通过 Responses SSE 完成两轮定时检测，各取得 3 条样本。6 条样本均有独立的用量记录，账号、分组和 Key ID 全部匹配。两轮模拟样本的公开结果均为「结果不确定」。另外通过实际网关验证了同两账号的 Chat Completions JSON 请求归属。

暂停清场后，专组为空，两个账号仍分别保有业务分组关联。容器重启后保留同样的公开结果和轮次 ID。SQLite 备份恢复后完整性检查返回 `ok`，包含两个目标和两条已完成任务。恢复调度命令解除暂停。

`go test ./...` 运行本地回归。生产验收按账号类型和协议记录实测覆盖范围。上线时使用实际的专组、Key 和目标账号核对用量归属及公开 API。
