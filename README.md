# sub2api upstream status

[English](README.md) | [简体中文](README.zh-CN.md)

Public read-only Next.js panel for selected sub2api upstream account usage windows.

## Preview

### Desktop

![sub2api upstream status dashboard preview](docs/images/dashboard-preview.png)

### Mobile

![sub2api upstream status mobile dashboard preview](docs/images/dashboard-preview-mobile.png)

## Features

- Read-only public dashboard for selected upstream accounts
- Accounts automatically ordered by health: ready, warning, exhausted, then unavailable
- 5 hours and 7 days usage windows with reset time and countdown
- Time-progress recommendations, continuously adjusted by cross-checked early-reset probabilities
- The 7-day usage track overlays current usage (solid), recommended usage (pale green), and elapsed window share (inset circular dots)
- Runtime filtering of visible 5-hour and 7-day usage windows
- 5 hours and 7 days request counts and token usage, both per account and in dashboard summary
- OpenAI subscription plan badges next to each account platform
- Real-time concurrency capacity sync per account
- Available Codex usage-window reset credits per OpenAI OAuth account
- Remaining permanent Codex credits per OpenAI OAuth account, with cached quota fallback
- Official OpenAI service status and an independent, clearly labeled community Codex reset forecast
- Frontend auto refresh countdown with a per-browser pause switch
- Automatic language detection with Simplified Chinese, English, and Traditional Chinese
- Automatic time zone detection with a per-browser manual time zone selector
- Automatic light/dark theme detection with a per-browser manual theme selector
- Optional account name masking in the public API and UI

## Scriptable Widget

An iOS Scriptable widget is available at [`scriptable/sub2api-upstream-status-widget.js`](scriptable/sub2api-upstream-status-widget.js). It supports Home Screen and Lock Screen widget sizes. Set the Scriptable widget Parameter to your panel base URL; the script does not include a built-in URL.

## ScriptWidget Widget

A ScriptWidget package is available at [`scriptwidget/sub2api-upstream-status`](scriptwidget/sub2api-upstream-status). Import the package into ScriptWidget and set `widget-param` to your panel base URL. The package does not include a built-in URL.

## Configuration

Create `.env` from `.env.example`.

- `SUB2API_BASE_URL`: sub2api host, with or without `/api/v1`
- `SUB2API_ADMIN_API_KEY`: admin API key sent server-side as `x-api-key`
- `SUB2API_ACCOUNT_IDS`: comma or space separated upstream account IDs to show
- `SUB2API_PLATFORM_ORDER`: optional comma or space separated platform priority within the same availability tier (for example `openai` or `openai,kimi`; unlisted platforms follow without extra fixed ordering; `PLATFORM_ORDER` is also accepted)
- `MASK_ACCOUNT_NAMES`: set to `true` to mask account names in the public API and UI
- `DISPLAY_USAGE_WINDOWS`: visible usage windows, `5h`, `7d`, or `5h,7d` (default)
- Set `DISPLAY_PERMANENT_CREDITS=false` to hide the permanent credits card. The default is `true`.
- `ENABLE_ANNOUNCEMENTS`: show the latest active sub2api announcement, default `true`
- `REFRESH_INTERVAL_SECONDS`: browser polling interval, default `60`
- `OPENAI_STATUS_REFRESH_INTERVAL_SECONDS`: OpenAI Status polling and server cache interval, default `10`
- `OPENAI_STATUS_REQUEST_TIMEOUT_MS`: OpenAI Status request timeout, default `8000`
- `DNS_BUDGET_STATUS_URL`: optional full URL of the DNS budget controller's `/v1/status` endpoint. The dashboard server reads it every 60 seconds while automatic refresh is enabled. Leave blank to hide the banner. Container deployments need an address reachable from inside the dashboard container.
- `DNS_BUDGET_VISIBLE_DOMAINS`: optional comma- or whitespace-separated list of exact domain names to display under DNS routing. Leave blank to show every domain returned by the controller. This setting only filters the DNS routing list.
- `CODEX_RESET_FORECAST_ENABLED`: enable the community early-reset forecast, default `true`
- `CODEX_RESET_FORECAST_REFRESH_INTERVAL_SECONDS`: browser polling and server cache interval, default `120` (range `30-3600`)
- `CODEX_RESET_FORECAST_REQUEST_TIMEOUT_MS`: forecast request timeout, default `8000` (range `1000-30000`)
- `CODEX_RESET_FORECAST_MAX_AGE_SECONDS`: maximum forecast age accepted for calculation, default `1800` (range `300-86400`)
- `NEXT_PUBLIC_PANEL_TITLE`: dashboard title

The admin key is only read by the Next.js server route. It is not returned to the browser.

## Model fingerprint card

Set `MODEL_MONITOR_BASE_URL` to the independent monitor's base URL as seen by the panel server. With host networking on the same machine this can be `http://127.0.0.1:8090`. The panel reads `GET /public/v1/accounts` without credentials and joins the results to visible accounts by numeric ID. Set `MODEL_MONITOR_INSTANCE_ID` to the monitor's `instanceId` to check that both services refer to the same Sub2API instance.

Set `MODEL_MONITOR_MODEL_NAMES='{"gpt-6.2-sol":"GPT-6.2 Sol"}'` in the panel environment to label model IDs. Unmapped IDs appear verbatim. The card shows one row per tested model and the requested reasoning effort when available. The latest attempt and the last scored observation can have different timestamps, for example when an idle account skips its next test.

See the [desktop](docs/images/model-fingerprint-preview.png) and [mobile](docs/images/model-fingerprint-preview-mobile.png) screenshots of a three-model demo account.

## Early-reset Forecast

The server reads only the public [Codex Reset forecast API](https://codex-reset.com/api/forecast). The panel shows its published 24-hour and 48-hour probabilities, the last verified global reset time, and a shortcut to the [forecast site](https://codex-reset.com/). Stale or invalid data is excluded from usage recommendations; the last successful forecast remains visible as stale if a later request fails. The former `CODEX_RESET_FORECAST_SOURCES` setting is ignored.

Forecast requests are made only by this panel server. No sub2api URL, admin key, account name, or account usage is sent to a forecast provider. These are unofficial community estimates and are not an OpenAI commitment.

The base recommendation is simply the elapsed share of the current window: `elapsed time / full window duration`. A fresh forecast raises that target using the expected value of the site's published 24-hour and 48-hour probabilities, including its signal floor. The unscoped global forecast affects only the 7-day window, not the account-specific 5-hour window. Stale, invalid, or unavailable forecasts leave the time-based recommendation unchanged.

The 7-day window keeps all three readings on one track: solid color shows current usage, pale green shows the recommendation, and inset circular dots mark the elapsed share of the window. The 5-hour track omits the dots to keep short-window scanning compact. The current-usage layer remains green, amber, or red according to consumption level and covers the recommendation beneath it.

## Local Development

```bash
npm install
npm run dev
```

Open `http://localhost:3000`.

## Checks

```bash
npm run typecheck
npm test
npm run build
```

## Docker

```bash
docker compose up -d --build
```

The container listens on port `3000`. If deployed on the same Docker network as sub2api, `SUB2API_BASE_URL` can point at the internal service URL.
