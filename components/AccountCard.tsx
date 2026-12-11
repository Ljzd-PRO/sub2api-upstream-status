"use client";

import {
  AlertTriangle,
  Ban,
  CalendarClock,
  CheckCircle2,
  CircleOff,
  Coins,
  Gauge,
  RotateCcw,
  TimerReset
} from "lucide-react";

import { ModelFingerprintCard } from "@/components/ModelFingerprintCard";
import { WindowMeter } from "@/components/WindowMeter";
import { formatDateTime, formatPercent, platformLabel } from "@/lib/format";
import type { AppLocale, TFunction } from "@/lib/i18n";
import type {
  CodexResetForecastPayload,
  HealthStatus,
  PanelAccountStatus,
  PanelConcurrency,
  UsageWindowKey
} from "@/lib/types";

interface AccountCardProps {
  account: PanelAccountStatus;
  locale: AppLocale;
  timeZone: string;
  t: TFunction;
  visibleUsageWindows: UsageWindowKey[];
  displayPermanentCredits?: boolean;
  resetForecast: CodexResetForecastPayload | null;
}

export function AccountCard({
  account,
  locale,
  timeZone,
  t,
  visibleUsageWindows,
  displayPermanentCredits = true,
  resetForecast
}: AccountCardProps) {
  const HealthIcon = healthIcon(account.health);
  const planLabel = planTypeLabel(account.planType, t);

  return (
    <article className="account-card" data-health={account.health}>
      <header className="account-card__header">
        <div className="account-card__title">
          <div className="account-card__badges">
            <span className="platform-badge">{platformLabel(account.platform)}</span>
            <span
              className="plan-badge"
              data-plan={account.planType ?? "unknown"}
              title={planLabel}
            >
              {planLabel}
            </span>
          </div>
          <h2 title={account.name}>{account.name}</h2>
          <span className="account-card__id">#{account.id}</span>
        </div>
        <span className="health-pill" data-health={account.health}>
          <HealthIcon size={14} aria-hidden />
          {healthLabel(account.health, t)}
        </span>
      </header>

      <div className="account-card__meta">
        <span>{typeLabel(account.type, t)}</span>
        <span>{statusLabel(account.status, t)}</span>
        <span>{account.schedulable ? t("account.schedulable") : t("account.notSchedulable")}</span>
      </div>

      {account.concurrency.available ? (
        <ConcurrencyMeter concurrency={account.concurrency} t={t} />
      ) : null}

      {account.resetCredits.supported ? (
        <ResetCreditsCount
          availableCount={account.resetCredits.availableCount}
          nearestExpiresAt={account.resetCredits.nearestExpiresAt}
          locale={locale}
          timeZone={timeZone}
          t={t}
        />
      ) : null}

      {displayPermanentCredits && account.permanentCredits.supported ? (
        <section
          className="permanent-credits"
          data-state={
            account.permanentCredits.unlimited || (account.permanentCredits.balance ?? 0) > 0
              ? "available"
              : account.permanentCredits.balance == null ? "unknown" : "empty"
          }
          aria-label={t("account.permanentCredits")}
        >
          <div className="permanent-credits__top">
            <div className="permanent-credits__label">
              <Coins size={16} aria-hidden />
              <span>{t("account.permanentCredits")}</span>
            </div>
            <strong>
              {account.permanentCredits.unlimited
                ? t("account.creditsUnlimited")
                : account.permanentCredits.balance == null
                  ? t("common.noData")
                  : (
                    <>
                      {new Intl.NumberFormat(locale, { maximumFractionDigits: 10 }).format(account.permanentCredits.balance)}
                      <span className="permanent-credits__unit">credit</span>
                    </>
                  )}
            </strong>
          </div>
          <small>{t("account.permanentCreditsHelp")}</small>
        </section>
      ) : null}

      {account.fingerprint ? (
        <ModelFingerprintCard data={account.fingerprint} locale={locale} timeZone={timeZone} t={t} />
      ) : null}

      <div className="window-list">
        {visibleUsageWindows.includes("5h") ? (
          <WindowMeter
            window={account.windows.fiveHour}
            planType={account.planType}
            resetForecast={resetForecast}
            locale={locale}
            timeZone={timeZone}
            t={t}
          />
        ) : null}
        {visibleUsageWindows.includes("7d") || visibleUsageWindows.includes("monthly") ? (
          <WindowMeter
            window={
              account.platform.toLowerCase() === "kimi" && account.windows.monthly
                ? account.windows.monthly
                : account.windows.sevenDay
            }
            planType={account.planType}
            resetForecast={resetForecast}
            locale={locale}
            timeZone={timeZone}
            t={t}
          />
        ) : null}
      </div>

      <footer className="account-card__footer">
        <span>{t("common.updated")} {formatDateTime(account.updatedAt, locale, t("common.unknown"), timeZone)}</span>
        <span>{t("common.lastUsed")} {formatDateTime(account.lastUsedAt, locale, t("common.unknown"), timeZone)}</span>
      </footer>

      {account.rateLimitResetAt ? (
        <div className="account-card__notice">
          <TimerReset size={14} aria-hidden />
          {t("account.rateLimitResets")} {formatDateTime(account.rateLimitResetAt, locale, t("common.unknown"), timeZone)}
        </div>
      ) : null}

      {account.errorMessage || account.usageError ? (
        <div className="account-card__notice account-card__notice--error">
          <AlertTriangle size={14} aria-hidden />
          <span>{account.errorMessage || account.usageError}</span>
        </div>
      ) : null}
    </article>
  );
}

function planTypeLabel(planType: string | null, t: TFunction): string {
  if (!planType) return t("account.planUnknown");
  switch (planType) {
    case "plus":
      return "Plus";
    case "pro":
      return "Pro200";
    case "prolite":
      return "Pro100";
    case "team":
      return "Team";
    case "business":
      return "Business";
    case "enterprise":
      return "Enterprise";
    case "coding":
      return t("account.planCoding");
    case "api":
      return t("account.planApi");
    default:
      return planType
        .split("-")
        .filter(Boolean)
        .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
        .join(" ") || t("account.planUnknown");
  }
}

function ResetCreditsCount({
  availableCount,
  nearestExpiresAt,
  locale,
  timeZone,
  t
}: {
  availableCount: number | null;
  nearestExpiresAt: string | null;
  locale: AppLocale;
  timeZone: string;
  t: TFunction;
}) {
  const state = availableCount == null ? "unknown" : availableCount > 0 ? "available" : "empty";

  return (
    <section className="reset-credits" data-state={state}>
      <div className="reset-credits__top">
        <div className="reset-credits__label">
          <RotateCcw size={16} aria-hidden />
          <span>{t("account.resetCredits")}</span>
        </div>
        <strong>
          {availableCount == null
            ? t("common.noData")
            : `${availableCount} ${t("account.resetCreditsUnit")}`}
        </strong>
      </div>
      <div className="reset-credits__details">
        <small className="reset-credits__help">{t("account.resetCreditsHelp")}</small>
        <div className="reset-credits__expiry">
          <CalendarClock size={14} aria-hidden />
          <span>{t("account.resetCreditsNearestExpiry")}</span>
          {nearestExpiresAt ? (
            <time dateTime={nearestExpiresAt}>
              {formatDateTime(nearestExpiresAt, locale, t("common.noData"), timeZone)}
            </time>
          ) : (
            <span className="reset-credits__expiry-value">{t("common.noData")}</span>
          )}
        </div>
      </div>
    </section>
  );
}

function ConcurrencyMeter({ concurrency, t }: { concurrency: PanelConcurrency; t: TFunction }) {
  const value =
    concurrency.utilization == null
      ? concurrency.limit != null
        ? 100
        : 0
      : Math.max(0, Math.min(100, concurrency.utilization));

  return (
    <section className="concurrency-meter" data-state={concurrency.state}>
      <div className="concurrency-meter__top">
        <div className="concurrency-meter__label">
          <Gauge size={15} aria-hidden />
          <span>{t("account.concurrencyCapacity")}</span>
        </div>
        <strong>{formatConcurrencyText(concurrency, t)}</strong>
      </div>
      <div className="meter-track" aria-label={t("account.concurrencyCapacity")}>
        <div className="meter-track__fill" style={{ width: `${value}%` }} />
      </div>
      <small>{t(concurrency.utilization == null ? "account.concurrencyCapacityHelp" : "account.concurrencyUsageHelp")}</small>
    </section>
  );
}

function formatConcurrencyText(concurrency: PanelConcurrency, t: TFunction): string {
  if (concurrency.used != null && concurrency.limit != null) {
    return `${concurrency.used} / ${concurrency.limit} · ${formatPercent(concurrency.utilization, t("common.noData"))}`;
  }

  if (concurrency.limit != null) {
    return `${concurrency.limit} ${t("account.concurrencySlots")}`;
  }

  if (concurrency.used != null) {
    return `${concurrency.used} ${t("account.concurrencyUsed")}`;
  }

  return t("common.noData");
}

function healthLabel(health: HealthStatus, t: TFunction): string {
  switch (health) {
    case "ok":
      return t("health.ok");
    case "warning":
      return t("health.warning");
    case "exhausted":
      return t("health.exhausted");
    default:
      return t("health.unavailable");
  }
}

function statusLabel(status: string, t: TFunction): string {
  switch (status) {
    case "active":
      return t("status.active");
    case "inactive":
      return t("status.inactive");
    case "error":
      return t("status.error");
    default:
      return status;
  }
}

function typeLabel(type: string, t: TFunction): string {
  switch (type) {
    case "oauth":
      return t("type.oauth");
    case "setup-token":
      return t("type.setup-token");
    case "apikey":
      return t("type.apikey");
    case "upstream":
      return t("type.upstream");
    case "bedrock":
      return t("type.bedrock");
    case "service_account":
      return t("type.service_account");
    default:
      return type;
  }
}

function healthIcon(health: HealthStatus) {
  switch (health) {
    case "ok":
      return CheckCircle2;
    case "warning":
      return AlertTriangle;
    case "exhausted":
      return CircleOff;
    default:
      return Ban;
  }
}
