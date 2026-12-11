# sub2api upstream status

[English](README.md) | [简体中文](README.zh-CN.md)

面向指定 sub2api 上游账号的公开只读 Next.js 面板，用于查看额度窗口和窗口内使用量。

## 展示图

### 桌面端

![sub2api 上游状态面板展示图](docs/images/dashboard-preview.png)

### 移动端

![sub2api 上游状态面板移动端展示图](docs/images/dashboard-preview-mobile.png)

## 功能

- 公开只读面板，无需登录即可查看选定上游账号状态
- 展示 `5 小时` 与 `7 天` 用量窗口、窗口结束时间和倒计时
- 按窗口已过时间给出建议进度，并使用交叉验证后的提前重置概率连续调整
- 在 `7 天` 用量进度条内叠加显示当前用量（实色）、推荐用量（浅绿色）和窗口已过占比（内缩圆点）
- 展示 `5 小时` 与 `7 天` 两个窗口内的请求数和 Token 消耗，包含账号级和顶部汇总
- 在账号平台右侧显示 OpenAI 套餐类型
- 每个账号的实时并发容量同步
- 显示每个 OpenAI OAuth 账号可用的 Codex 用量窗口重置次数
- 展示 OpenAI 官方服务状态，以及独立且明确标注为非官方的 Codex 社区重置预测
- 前端自动刷新，显示剩余刷新时间，并支持按浏览器单独暂停
- 自动检测用户语言，支持简体中文、英文、繁体中文
- 自动检测用户时区，并支持按浏览器手动切换时区
- 自动检测系统浅色/深色主题，并支持按浏览器手动切换主题
- 支持通过环境变量对公开面板中的账号名做模糊处理
- 支持通过环境变量筛选显示 5 小时和 7 天用量窗口

## Scriptable 小组件

iOS Scriptable 小组件脚本位于 [`scriptable/sub2api-upstream-status-widget.js`](scriptable/sub2api-upstream-status-widget.js)，支持主屏幕和锁屏各尺寸。必须在 Scriptable 小组件配置的“参数”中填写面板基础 URL；脚本内不内置站点地址。

## ScriptWidget 小组件

ScriptWidget 小组件包位于 [`scriptwidget/sub2api-upstream-status`](scriptwidget/sub2api-upstream-status)。将该包导入 ScriptWidget 后，需要在小组件配置中将 `widget-param` 设置为面板基础 URL；包内不内置站点地址。

## 配置

基于 `.env.example` 创建 `.env`。

- `SUB2API_BASE_URL`：sub2api 地址，可以带或不带 `/api/v1`
- `SUB2API_ADMIN_API_KEY`：服务端请求 sub2api admin API 时使用的 `x-api-key`
- `SUB2API_ACCOUNT_IDS`：要展示的上游账号 ID，支持逗号或空格分隔
- `SUB2API_PLATFORM_ORDER`：可选，同一可用性层级内的上游平台优先顺序，支持逗号或空格分隔（如 `openai` 或 `openai,kimi`，未列出的平台跟在后面且彼此不额外固定顺序；同时兼容 `PLATFORM_ORDER`）
- `MASK_ACCOUNT_NAMES`：设为 `true` 时，在公开 API 和前端 UI 中模糊账号名
- `DISPLAY_USAGE_WINDOWS`：显示的用量窗口，可设为 `5h`、`7d` 或默认的 `5h,7d`
- 设置 `DISPLAY_PERMANENT_CREDITS=false` 可隐藏永久点数卡片。默认值为 `true`。
- `ENABLE_ANNOUNCEMENTS`：是否显示 sub2api 最新的有效公告，默认 `true`
- `REFRESH_INTERVAL_SECONDS`：浏览器轮询刷新间隔，默认 `60`
- `OPENAI_STATUS_REFRESH_INTERVAL_SECONDS`：OpenAI 状态轮询及服务端缓存间隔，默认 `10`
- `OPENAI_STATUS_REQUEST_TIMEOUT_MS`：OpenAI 状态请求超时时间，默认 `8000`
- `DNS_BUDGET_STATUS_URL`：可选，填写 DNS 流量预算控制器的完整 `/v1/status` 地址。开启自动刷新时面板每 60 秒读取，未设置时隐藏组件。Docker 部署应使用面板容器能够访问的地址。
- `DNS_BUDGET_VISIBLE_DOMAINS`：可选，填写「DNS 线路」中要显示的完整域名，支持逗号或空白分隔。留空时显示控制器返回的所有域名。此设置仅筛选「DNS 线路」列表。
- `CODEX_RESET_FORECAST_ENABLED`：是否启用社区提前重置预测，默认 `true`
- `CODEX_RESET_FORECAST_REFRESH_INTERVAL_SECONDS`：浏览器轮询及服务端缓存间隔，默认 `120`，范围 `30-3600`
- `CODEX_RESET_FORECAST_REQUEST_TIMEOUT_MS`：预测请求超时，默认 `8000`，范围 `1000-30000`
- `CODEX_RESET_FORECAST_MAX_AGE_SECONDS`：允许参与计算的预测数据最大年龄，默认 `1800`，范围 `300-86400`
- `NEXT_PUBLIC_PANEL_TITLE`：面板标题

admin key 只在 Next.js 服务端路由中读取，不会返回给浏览器。

## 模型指纹检测卡片

将 `MODEL_MONITOR_BASE_URL` 设为面板服务端能访问的检测服务基础地址。同机且使用宿主网络时可填 `http://127.0.0.1:8090`。面板无需密钥即可读取 `GET /public/v1/accounts`，按账号 ID 将观测结果关联到已展示的账号。可将 `MODEL_MONITOR_INSTANCE_ID` 设置为检测服务的 `instanceId`，校验数据来源。

在面板环境中设置 `MODEL_MONITOR_MODEL_NAMES='{"gpt-6.2-sol":"GPT-6.2 Sol"}'` 即可配置显示名，未映射的模型显示原始 ID。每个测试模型独占一行，有明确的请求思考等级时一并展示。账号闲置而跳过一轮时，卡片可同时展示最近一次取得的指纹及本轮跳过的时间。

三模型演示账号提供[桌面效果图](docs/images/model-fingerprint-preview.png)和[手机效果图](docs/images/model-fingerprint-preview-mobile.png)。

## 提前重置预测

面板服务端只读取 [Codex Reset 预测接口](https://codex-reset.com/api/forecast)。组件显示网站发布的未来 24/48 小时概率、上次已确认的全局重置时间，并提供直达[预测网站](https://codex-reset.com/)的入口。过期或无效数据不参与推荐用量计算；后续请求失败时保留上次有效结果并标为过期。旧配置 `CODEX_RESET_FORECAST_SOURCES` 将被忽略。

预测请求只由本面板服务端发起，不会向预测网站发送 sub2api 地址、admin key、账号名或账号用量。预测属于非官方社区估算，不代表 OpenAI 的承诺。

基础建议采用简单的“已过时间 / 完整窗口时长”。预测有效时，再按网站发布的未来 24 小时和 48 小时概率（包括其信号下限）的期望值提高建议进度。未注明窗口的全局预测只影响 7 天窗口，不影响账号专属的 5 小时窗口。预测过期、无效或不可用时，建议值保持为基础时间进度。

`7 天` 窗口只使用一条进度条：实色表示当前用量，浅绿色表示推荐用量，内缩圆点表示窗口已过时间占比。`5 小时` 进度条不显示圆点，以降低短窗口信息的视觉密度。当前用量会根据消耗程度显示为绿、橙或红色，并覆盖下方的推荐用量层。

## 本地开发

```bash
npm install
npm run dev
```

打开 `http://localhost:3000`。

## 检查

```bash
npm run typecheck
npm test
npm run build
```

## Docker

```bash
docker compose up -d --build
```

容器监听 `3000` 端口。如果与 sub2api 部署在同一个 Docker 网络中，`SUB2API_BASE_URL` 可以直接指向 sub2api 的内部服务地址。
