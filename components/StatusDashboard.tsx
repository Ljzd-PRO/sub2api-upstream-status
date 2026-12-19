"use client";

import {
  Activity,
  AlertTriangle,
  CalendarDays,
  Clock3,
  Eye,
  Megaphone,
  RefreshCw,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  X
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { AccountCard } from "@/components/AccountCard";
import { AnnouncementModal } from "@/components/AnnouncementModal";
import { CodexResetForecastBanner } from "@/components/CodexResetForecastBanner";
import { OpenAIStatusBanner } from "@/components/OpenAIStatusBanner";
import { RouteStatusBanner } from "@/components/RouteStatusBanner";
import { ThemeMenu } from "@/components/ThemeMenu";
import { compareAccountCards } from "@/lib/account-card-order";
import { formatCompactNumber, formatDateTime, platformLabel } from "@/lib/format";
import { appLocales, useI18n, type AppLocale, type LocaleChoice } from "@/lib/i18n";
import {
  autoRefreshStorageKey,
  liveRefreshIntervalSeconds,
  normalizeRefreshIntervalSeconds,
  secondsUntil,
  shouldAutoRefresh
} from "@/lib/refresh";
import { useTimeZone, type TimeZoneChoice } from "@/lib/timezone";
import type {
  AnnouncementPayload,
  CodexResetForecastPayload,
  HealthStatus,
  LiveConcurrencyPayload,
  OpenAIStatusPayload,
  PanelAnnouncement,
  PanelPayload,
  RouteStatusPayload,
  UsageWindowKey
} from "@/lib/types";

type HealthFilter = "all" | HealthStatus;

interface ApiError {
  error?: string;
}

const announcementReadStorageKey = "sub2api-upstream-status.announcement-read-version";

export function StatusDashboard() {
  const [data, setData] = useState<PanelPayload | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [search, setSearch] = useState("");
  const [platform, setPlatform] = useState("all");
  const [health, setHealth] = useState<HealthFilter>("all");
  const filtersDialogRef = useRef<HTMLDialogElement>(null);
  const [autoRefreshEnabled, setAutoRefreshEnabledState] = useState(true);
  const [nextRefreshAt, setNextRefreshAt] = useState<number | null>(null);
  const [remainingSeconds, setRemainingSeconds] = useState<number | null>(null);
  const [openAIStatus, setOpenAIStatus] = useState<OpenAIStatusPayload | null>(null);
  const [openAIStatusLoading, setOpenAIStatusLoading] = useState(true);
  const [resetForecast, setResetForecast] = useState<CodexResetForecastPayload | null>(null);
  const [resetForecastLoading, setResetForecastLoading] = useState(true);
  const [routeStatus, setRouteStatus] = useState<RouteStatusPayload | null>(null);
  const [announcementStatus, setAnnouncementStatus] = useState<AnnouncementPayload | null>(null);
  const [announcementOpen, setAnnouncementOpen] = useState(false);
  const [announcementUnread, setAnnouncementUnread] = useState(false);
  const inFlight = useRef(false);
  const liveInFlight = useRef(false);
  const openAIStatusInFlight = useRef(false);
  const resetForecastInFlight = useRef(false);
  const routeStatusInFlight = useRef(false);
  const announcementInFlight = useRef(false);
  const announcementRef = useRef<PanelAnnouncement | null>(null);
  const dataRef = useRef<PanelPayload | null>(null);
  const autoRefreshEnabledRef = useRef(true);
  const { choice: localeChoice, locale, setChoice: setLocaleChoice, t } = useI18n();
  const {
    choice: timeZoneChoice,
    detectedTimeZone,
    options: timeZoneOptions,
    setChoice: setTimeZoneChoice,
    timeZone
  } = useTimeZone();

  const scheduleNextRefresh = useCallback((intervalSeconds: number | null | undefined) => {
    if (!autoRefreshEnabledRef.current) {
      setNextRefreshAt(null);
      setRemainingSeconds(null);
      return;
    }

    const next = Date.now() + normalizeRefreshIntervalSeconds(intervalSeconds) * 1000;
    setNextRefreshAt(next);
    setRemainingSeconds(secondsUntil(next));
  }, []);

  const load = useCallback(async (background = false) => {
    if (inFlight.current) return;
    inFlight.current = true;
    setError(null);
    if (background) setRefreshing(true);
    else setLoading(true);

    try {
      const response = await fetch("/api/upstream-status", { cache: "no-store" });
      const payload = (await response.json()) as PanelPayload | ApiError;
      if (!response.ok) {
        throw new Error("error" in payload && payload.error ? payload.error : "status request failed");
      }
      const nextData = payload as PanelPayload;
      dataRef.current = nextData;
      setData(nextData);
      scheduleNextRefresh(nextData.refreshIntervalSeconds);
    } catch (err) {
      setError(err instanceof Error ? err.message : "status request failed");
      scheduleNextRefresh(dataRef.current?.refreshIntervalSeconds);
    } finally {
      inFlight.current = false;
      setLoading(false);
      setRefreshing(false);
    }
  }, [scheduleNextRefresh]);

  useEffect(() => {
    const stored = window.localStorage.getItem(autoRefreshStorageKey);
    if (stored === "false") {
      autoRefreshEnabledRef.current = false;
      setAutoRefreshEnabledState(false);
      setNextRefreshAt(null);
      setRemainingSeconds(null);
    }
  }, []);

  useEffect(() => {
    void load(false);
  }, [load]);

  const loadOpenAIStatus = useCallback(async () => {
    if (openAIStatusInFlight.current) return;
    openAIStatusInFlight.current = true;

    try {
      const response = await fetch("/api/openai-status", { cache: "no-store" });
      const payload = (await response.json()) as OpenAIStatusPayload | ApiError;
      if (!response.ok || !("overall" in payload)) {
        throw new Error("OpenAI status request failed");
      }
      setOpenAIStatus(payload);
    } catch {
      setOpenAIStatus((current) => current ? { ...current, stale: true } : null);
    } finally {
      openAIStatusInFlight.current = false;
      setOpenAIStatusLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadOpenAIStatus();
  }, [loadOpenAIStatus]);

  const loadResetForecast = useCallback(async () => {
    if (resetForecastInFlight.current) return;
    resetForecastInFlight.current = true;

    try {
      const response = await fetch("/api/codex-reset-forecast", { cache: "no-store" });
      const payload = (await response.json()) as CodexResetForecastPayload | ApiError;
      if (!response.ok || !("state" in payload)) {
        throw new Error("Codex reset forecast request failed");
      }
      setResetForecast(payload);
    } catch {
      setResetForecast((current) => current ? { ...current, stale: true } : null);
    } finally {
      resetForecastInFlight.current = false;
      setResetForecastLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadResetForecast();
  }, [loadResetForecast]);

  const loadRouteStatus = useCallback(async () => {
    if (routeStatusInFlight.current) return;
    routeStatusInFlight.current = true;
    try {
      const response = await fetch("/api/route-status", { cache: "no-store" });
      if (!response.ok) throw new Error("Route status request failed");
      setRouteStatus(await response.json() as RouteStatusPayload);
    } catch {
      setRouteStatus((previous) => previous?.snapshot ? { ...previous, stale: true } : previous);
    } finally {
      routeStatusInFlight.current = false;
    }
  }, []);

  useEffect(() => {
    void loadRouteStatus();
  }, [loadRouteStatus]);

  useEffect(() => {
    if (!autoRefreshEnabled || routeStatus?.enabled !== true) return;

    const refresh = () => {
      if (document.visibilityState === "visible") void loadRouteStatus();
    };
    const interval = window.setInterval(
      refresh, normalizeRefreshIntervalSeconds(routeStatus.refreshIntervalSeconds) * 1000
    );
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [autoRefreshEnabled, loadRouteStatus, routeStatus?.enabled, routeStatus?.refreshIntervalSeconds]);

  const loadAnnouncement = useCallback(async () => {
    if (announcementInFlight.current) return;
    announcementInFlight.current = true;

    try {
      const response = await fetch("/api/announcement", { cache: "no-store" });
      const payload = (await response.json()) as AnnouncementPayload | ApiError;
      if (!response.ok || !("enabled" in payload)) {
        throw new Error("announcement request failed");
      }

      setAnnouncementStatus(payload);
      announcementRef.current = payload.announcement;
      if (!payload.enabled || !payload.announcement) {
        setAnnouncementOpen(false);
        setAnnouncementUnread(false);
        return;
      }

      const readVersion = window.localStorage.getItem(announcementReadStorageKey);
      if (readVersion !== payload.announcement.version) {
        window.localStorage.removeItem(announcementReadStorageKey);
        setAnnouncementUnread(true);
        setAnnouncementOpen(true);
      } else {
        setAnnouncementUnread(false);
      }
    } catch {
      // Announcement availability must not affect account status loading.
    } finally {
      announcementInFlight.current = false;
    }
  }, []);

  useEffect(() => {
    void loadAnnouncement();
  }, [loadAnnouncement]);

  useEffect(() => {
    if (!autoRefreshEnabled || announcementStatus?.enabled === false) return;

    const intervalSeconds = normalizeRefreshIntervalSeconds(
      announcementStatus?.refreshIntervalSeconds ?? data?.refreshIntervalSeconds
    );
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") void loadAnnouncement();
    }, intervalSeconds * 1000);

    const onVisibility = () => {
      if (document.visibilityState === "visible") void loadAnnouncement();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [
    announcementStatus?.enabled,
    announcementStatus?.refreshIntervalSeconds,
    autoRefreshEnabled,
    data?.refreshIntervalSeconds,
    loadAnnouncement
  ]);

  useEffect(() => {
    if (!autoRefreshEnabled) return;

    void loadOpenAIStatus();
    const intervalSeconds = normalizeOpenAIRefreshInterval(
      openAIStatus?.refreshIntervalSeconds
    );
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") {
        void loadOpenAIStatus();
      }
    }, intervalSeconds * 1000);

    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        void loadOpenAIStatus();
      }
    };

    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [
    autoRefreshEnabled,
    loadOpenAIStatus,
    openAIStatus?.refreshIntervalSeconds
  ]);

  useEffect(() => {
    if (!autoRefreshEnabled || resetForecast?.enabled === false) return;

    void loadResetForecast();
    const intervalSeconds = normalizeForecastRefreshInterval(
      resetForecast?.refreshIntervalSeconds
    );
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") void loadResetForecast();
    }, intervalSeconds * 1000);
    const onVisibility = () => {
      if (document.visibilityState === "visible") void loadResetForecast();
    };

    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [
    autoRefreshEnabled,
    loadResetForecast,
    resetForecast?.enabled,
    resetForecast?.refreshIntervalSeconds
  ]);

  useEffect(() => {
    if (!autoRefreshEnabled || nextRefreshAt === null) {
      setRemainingSeconds(null);
      return;
    }

    const updateCountdown = () => {
      setRemainingSeconds(secondsUntil(nextRefreshAt));
    };
    updateCountdown();
    const interval = window.setInterval(updateCountdown, 1000);

    return () => window.clearInterval(interval);
  }, [autoRefreshEnabled, nextRefreshAt]);

  useEffect(() => {
    if (!autoRefreshEnabled) return;

    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible" && shouldAutoRefresh(autoRefreshEnabled, nextRefreshAt)) {
        void load(true);
      }
    }, 500);

    return () => window.clearInterval(interval);
  }, [autoRefreshEnabled, load, nextRefreshAt]);

  useEffect(() => {
    const onVisibility = () => {
      if (
        document.visibilityState === "visible" &&
        shouldAutoRefresh(autoRefreshEnabledRef.current, nextRefreshAt)
      ) {
        void load(true);
      }
    };

    document.addEventListener("visibilitychange", onVisibility);
    return () => document.removeEventListener("visibilitychange", onVisibility);
  }, [load, nextRefreshAt]);

  const loadLiveConcurrency = useCallback(async () => {
    if (liveInFlight.current) return;
    if (!dataRef.current) return;

    liveInFlight.current = true;

    try {
      const response = await fetch("/api/upstream-status/live", { cache: "no-store" });
      const payload = (await response.json()) as LiveConcurrencyPayload | ApiError;
      if (!response.ok || !("accounts" in payload)) return;

      const liveConcurrencyById = new Map(
        payload.accounts.map((account) => [account.id, account.concurrency] as const)
      );
      const current = dataRef.current;
      if (!current) return;

      const nextAccounts = current.accounts.map((account) => {
        const liveConcurrency = liveConcurrencyById.get(account.id);
        if (!liveConcurrency) return account;
        return {
          ...account,
          concurrency: liveConcurrency
        };
      });

      const nextData = {
        ...current,
        accounts: nextAccounts
      };
      dataRef.current = nextData;
      setData(nextData);
    } catch {
      // Best-effort live concurrency sync.
    } finally {
      liveInFlight.current = false;
    }
  }, []);

  useEffect(() => {
    if (!autoRefreshEnabled || !data?.accounts.length) return;

    void loadLiveConcurrency();

    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") {
        void loadLiveConcurrency();
      }
    }, liveRefreshIntervalSeconds * 1000);

    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        void loadLiveConcurrency();
      }
    };

    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [autoRefreshEnabled, data?.accounts.length, loadLiveConcurrency]);

  const setAutoRefreshEnabled = useCallback(
    (enabled: boolean) => {
      autoRefreshEnabledRef.current = enabled;
      setAutoRefreshEnabledState(enabled);
      window.localStorage.setItem(autoRefreshStorageKey, enabled ? "true" : "false");

      if (enabled) {
        scheduleNextRefresh(dataRef.current?.refreshIntervalSeconds ?? data?.refreshIntervalSeconds);
        if (routeStatus?.enabled) void loadRouteStatus();
      } else {
        setNextRefreshAt(null);
        setRemainingSeconds(null);
      }
    },
    [data?.refreshIntervalSeconds, loadRouteStatus, routeStatus?.enabled, scheduleNextRefresh]
  );

  const platforms = useMemo(() => {
    const values = new Set(data?.accounts.map((account) => account.platform).filter(Boolean) ?? []);
    return Array.from(values).sort((a, b) => platformLabel(a).localeCompare(platformLabel(b)));
  }, [data]);

  const filteredAccounts = useMemo(() => {
    const query = search.trim().toLowerCase();
    return (data?.accounts ?? [])
      .filter((account) => platform === "all" || account.platform === platform)
      .filter((account) => health === "all" || account.health === health)
      .filter((account) => {
        if (!query) return true;
        return (
          account.name.toLowerCase().includes(query) ||
          String(account.id).includes(query) ||
          account.platform.toLowerCase().includes(query)
        );
      })
      .sort(compareAccountCards);
  }, [data, health, platform, search]);

  const title =
    data?.title && data.title !== "sub2api upstream status"
      ? data.title
      : t("app.title");
  const visibleUsageWindows: UsageWindowKey[] = data?.visibleUsageWindows ?? ["5h", "7d"];

  useEffect(() => {
    document.title = title;
  }, [title]);

  const closeAnnouncement = useCallback(() => {
    const current = announcementRef.current;
    if (current) {
      window.localStorage.setItem(announcementReadStorageKey, current.version);
    }
    setAnnouncementUnread(false);
    setAnnouncementOpen(false);
  }, []);

  const refreshAll = useCallback(() => {
    void Promise.all([
      load(true),
      loadOpenAIStatus(),
      loadResetForecast(),
      loadRouteStatus(),
      loadAnnouncement()
    ]);
  }, [load, loadAnnouncement, loadOpenAIStatus, loadResetForecast, loadRouteStatus]);

  const activeFilterCount = Number(platform !== "all") + Number(health !== "all");
  const healthyAccountCount = data?.accounts.filter((account) => account.health === "ok").length ?? 0;

  return (
    <main className="dashboard-shell">
      <header className="dashboard-header">
        <div className="dashboard-title">
          <div className="eyebrow">
            <Eye size={15} aria-hidden />
            {t("app.eyebrow")}
          </div>
          <h1>{title}</h1>
        </div>
        <div className="dashboard-tools">
          <div className="dashboard-actions">
            <label className="search-box">
              <Search size={17} aria-hidden />
              <input
                type="search"
                value={search}
                onChange={(event) => setSearch(event.target.value)}
                placeholder={t("filters.searchPlaceholder")}
                aria-label={t("filters.search")}
              />
            </label>
            <button
              className="icon-button toolbar__filter-button"
              type="button"
              aria-label={t("filters.show")}
              aria-controls="dashboard-filters"
              aria-haspopup="dialog"
              title={t("filters.show")}
              onClick={() => filtersDialogRef.current?.showModal()}
            >
              <SlidersHorizontal size={17} aria-hidden />
              {activeFilterCount > 0 ? <span className="toolbar__filter-count">{activeFilterCount}</span> : null}
            </button>
            <ThemeMenu t={t} />
            {announcementStatus?.enabled === true ? (
              <button
                className="icon-button announcement-button"
                type="button"
                onClick={() => setAnnouncementOpen(true)}
                disabled={!announcementStatus?.announcement}
                aria-label={t("action.announcement")}
                aria-haspopup="dialog"
                title={announcementStatus.announcement
                  ? t("action.announcement")
                  : t("announcement.empty")}
              >
                <Megaphone size={18} aria-hidden />
                {announcementUnread ? <i className="announcement-button__dot" aria-hidden /> : null}
              </button>
            ) : null}
            <button
              className="icon-button"
              type="button"
              onClick={refreshAll}
              disabled={refreshing}
              aria-label={t("action.refresh")}
              title={t("action.refresh")}
            >
              <RefreshCw size={18} aria-hidden className={refreshing ? "spin" : undefined} />
            </button>
          </div>
          <div className="toolbar__status">
            <span>
              {autoRefreshEnabled
                ? `${t("refresh.nextIn")} ${formatRefreshCountdown(remainingSeconds, t)}`
                : `${t("refresh.auto")} · ${t("refresh.paused")}`}
            </span>
            <span>{t("common.updated")} {formatDateTime(data?.generatedAt ?? null, locale, t("common.unknown"), timeZone)}</span>
          </div>
        </div>
      </header>

      {error ? (
        <div className="global-alert" role="alert">
          <AlertTriangle size={18} aria-hidden />
          <span>{error}</span>
        </div>
      ) : null}

      <section
        className="summary-grid"
        data-window-count={visibleUsageWindows.length}
        aria-label={t("common.accounts")}
      >
        <SummaryTile
          label={t("summary.accounts")}
          value={data?.summary.total ?? 0}
          detail={`${t("summary.schedulable")} ${data?.summary.schedulable ?? 0}`}
          icon={<Activity size={18} />}
        />
        {visibleUsageWindows.includes("5h") ? (
          <SummaryUsageTile
            label={t("window.5h")}
            requests={data?.summary.fiveHour.requests ?? 0}
            tokens={data?.summary.fiveHour.tokens ?? 0}
            icon={<Clock3 size={18} />}
            locale={locale}
            t={t}
          />
        ) : null}
        {visibleUsageWindows.includes("7d") ? (
          <SummaryUsageTile
            label={t("window.7d")}
            requests={data?.summary.sevenDay.requests ?? 0}
            tokens={data?.summary.sevenDay.tokens ?? 0}
            icon={<CalendarDays size={18} />}
            locale={locale}
            t={t}
          />
        ) : null}
        <SummaryTile
          label={t("summary.health")}
          value={data ? healthyAccountCount : "—"}
          detail={data ? `${t("summary.attention")} ${data.accounts.length - healthyAccountCount}` : undefined}
          icon={<ShieldCheck size={18} aria-hidden />}
        />
      </section>

      <dialog
        className="filters-dialog"
        ref={filtersDialogRef}
        id="dashboard-filters"
        aria-labelledby="dashboard-filters-title"
        onClick={(event) => {
          if (event.target !== event.currentTarget) return;
          const { left, right, top, bottom } = event.currentTarget.getBoundingClientRect();
          if (event.clientX < left || event.clientX > right || event.clientY < top || event.clientY > bottom) {
            event.currentTarget.close();
          }
        }}
      >
        <header className="filters-dialog__header">
          <h2 id="dashboard-filters-title">{t("filters.label")}</h2>
          <form method="dialog">
            <button className="icon-button" type="submit" aria-label={t("filters.hide")}>
              <X size={18} aria-hidden />
            </button>
          </form>
        </header>
        <div className="filters-dialog__fields">
          <label className="filter-field">
            <span>{t("filters.platform")}</span>
            <select value={platform} onChange={(event) => setPlatform(event.target.value)}>
              <option value="all">{t("filters.allPlatforms")}</option>
              {platforms.map((item) => (
                <option key={item} value={item}>{platformLabel(item)}</option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>{t("filters.health")}</span>
            <select value={health} onChange={(event) => setHealth(event.target.value as HealthFilter)}>
              <option value="all">{t("filters.allHealth")}</option>
              <option value="ok">{t("health.ok")}</option>
              <option value="warning">{t("health.warning")}</option>
              <option value="exhausted">{t("health.exhausted")}</option>
              <option value="unavailable">{t("health.unavailable")}</option>
            </select>
          </label>
          <label className="filter-field">
            <span>{t("filters.language")}</span>
            <select value={localeChoice} onChange={(event) => setLocaleChoice(event.target.value as LocaleChoice)}>
              <option value="auto">{t("language.auto")}</option>
              {appLocales.map((item) => (
                <option key={item} value={item}>{languageLabel(item)}</option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>{t("filters.timeZone")}</span>
            <select value={timeZoneChoice} onChange={(event) => setTimeZoneChoice(event.target.value as TimeZoneChoice)}>
              <option value="auto">{t("timezone.auto")} ({detectedTimeZone})</option>
              {timeZoneOptions.map((item) => (
                <option key={item} value={item}>{item}</option>
              ))}
            </select>
          </label>
        </div>
        <label className="auto-refresh-control">
          <input
            type="checkbox"
            checked={autoRefreshEnabled}
            onChange={(event) => setAutoRefreshEnabled(event.target.checked)}
          />
          <span>{t("refresh.auto")}</span>
        </label>
      </dialog>

      <div className="service-status-pair">
        <OpenAIStatusBanner
          data={openAIStatus}
          loading={openAIStatusLoading}
          locale={locale}
          timeZone={timeZone}
          t={t}
        />
        <CodexResetForecastBanner
          data={resetForecast}
          loading={resetForecastLoading}
          locale={locale}
          timeZone={timeZone}
          t={t}
        />
      </div>

      <RouteStatusBanner data={routeStatus} locale={locale} timeZone={timeZone} t={t} />

      {loading ? (
        <section className="account-grid" aria-label={t("common.loadingAccounts")}>
          {Array.from({ length: 6 }).map((_, index) => (
            <div className="account-card account-card--skeleton" key={index} />
          ))}
        </section>
      ) : filteredAccounts.length > 0 ? (
        <section className="account-grid" aria-label={t("common.accounts")}>
          {filteredAccounts.map((account) => (
            <AccountCard
              key={account.id}
              account={account}
              displayPermanentCredits={data?.displayPermanentCredits}
              locale={locale}
              timeZone={timeZone}
              t={t}
              visibleUsageWindows={visibleUsageWindows}
              resetForecast={resetForecast}
            />
          ))}
        </section>
      ) : (
        <section className="empty-state">
          <Search size={20} aria-hidden />
          <span>{t("common.noMatchingAccounts")}</span>
        </section>
      )}

      <AnnouncementModal
        announcement={announcementStatus?.announcement ?? null}
        locale={locale}
        onClose={closeAnnouncement}
        open={announcementOpen}
        timeZone={timeZone}
        t={t}
      />
    </main>
  );
}

function formatRefreshCountdown(seconds: number | null, t: ReturnType<typeof useI18n>["t"]): string {
  if (seconds === null) return t("common.unknown");
  return `${seconds}${t("refresh.seconds")}`;
}

function normalizeOpenAIRefreshInterval(value: number | null | undefined): number {
  if (!Number.isFinite(value)) return 10;
  return Math.min(3600, Math.max(10, Math.floor(value as number)));
}

function normalizeForecastRefreshInterval(value: number | null | undefined): number {
  if (!Number.isFinite(value)) return 120;
  return Math.min(3600, Math.max(30, Math.floor(value as number)));
}

function languageLabel(locale: AppLocale): string {
  switch (locale) {
    case "zh-CN":
      return "简体中文";
    case "zh-TW":
      return "繁體中文";
    default:
      return "English";
  }
}

function SummaryTile({
  label,
  value,
  detail,
  icon
}: {
  label: string;
  value: number | string;
  detail?: string;
  icon: React.ReactNode;
}) {
  return (
    <div className="summary-tile">
      <div className="summary-tile__icon">{icon}</div>
      <div>
        <span>{label}</span>
        <strong>{value}</strong>
        {detail ? <small>{detail}</small> : null}
      </div>
    </div>
  );
}

function SummaryUsageTile({
  label,
  requests,
  tokens,
  icon,
  locale,
  t
}: {
  label: string;
  requests: number;
  tokens: number;
  icon: React.ReactNode;
  locale: AppLocale;
  t: ReturnType<typeof useI18n>["t"];
}) {
  return (
    <div className="summary-tile summary-tile--usage">
      <div className="summary-tile__icon">{icon}</div>
      <div>
        <span>{label}</span>
        <div className="summary-usage">
          <div>
            <small>{t("account.windowRequests")}</small>
            <strong>{formatCompactNumber(requests, locale)}</strong>
          </div>
          <div>
            <small>{t("account.windowTokens")}</small>
            <strong>{formatCompactNumber(tokens, locale)}</strong>
          </div>
        </div>
      </div>
    </div>
  );
}
