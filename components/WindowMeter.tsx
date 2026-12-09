"use client";

import { CalendarDays, Clock } from "lucide-react";

import { computeForecastRecommendation } from "@/lib/codex-reset-recommendation";
import { formatCompactNumber, formatCountdown, formatDateTime, formatMoney, formatPercent } from "@/lib/format";
import type { AppLocale, TFunction } from "@/lib/i18n";
import type { CodexResetForecastPayload, PanelUsageWindow } from "@/lib/types";

interface WindowMeterProps {
  window: PanelUsageWindow;
  planType: string | null;
  resetForecast: CodexResetForecastPayload | null;
  locale: AppLocale;
  timeZone: string;
  t: TFunction;
}

const ELAPSED_DOT_STEP = 7.5;

export function WindowMeter({
  window,
  planType,
  resetForecast,
  locale,
  timeZone,
  t
}: WindowMeterProps) {
  const value = Math.max(0, Math.min(100, window.utilization ?? 0));
  const recommendation = computeForecastRecommendation(window, planType, resetForecast);
  const recommendedValue = Math.max(
    0,
    Math.min(100, recommendation.recommendedUtilization ?? 0)
  );
  const elapsedValue = Math.max(
    0,
    Math.min(100, recommendation.timeProgressUtilization ?? 0)
  );
  const elapsedDotPositions = window.key === "7d" || window.key === "monthly"
    ? getElapsedDotPositions(elapsedValue)
    : [];
  const hasStats = window.stats !== null;
  const label = window.key === "5h"
    ? t("window.5h")
    : window.key === "monthly"
      ? t("window.monthly")
      : t("window.7d");
  const recommendationText = formatRecommendationText(recommendation, t);

  return (
    <section className="window-meter" data-state={window.state}>
      <div className="window-meter__top">
        <div className="window-meter__label">
          {window.key === "5h" ? <Clock size={15} aria-hidden /> : <CalendarDays size={15} aria-hidden />}
          <span>{label}</span>
        </div>
        <strong>
          {t("window.consumed")} {formatPercent(window.utilization, t("common.noData"))}
        </strong>
      </div>

      <div
        className="meter-track"
        role="img"
        aria-label={`${label}: ${t("window.consumed")} ${formatPercent(window.utilization, t("common.noData"))}; ${recommendationText}`}
      >
        {recommendation.recommendedUtilization !== null ? (
          <div
            className="meter-track__recommended"
            style={{ width: `${recommendedValue}%` }}
            aria-hidden="true"
          />
        ) : null}
        <div
          className="meter-track__fill"
          style={{ width: `${value}%` }}
          aria-hidden="true"
        />
        {elapsedDotPositions.length > 0 ? (
          <div className="meter-track__elapsed" aria-hidden="true">
            {elapsedDotPositions.map((position, index) => (
              <span
                className={`meter-track__elapsed-dot${index === elapsedDotPositions.length - 1 ? " is-edge" : ""}`}
                key={position}
                style={{ left: `${position}%` }}
              />
            ))}
            <span
              className="meter-track__elapsed-marker"
              style={{ left: `${elapsedValue}%` }}
            />
          </div>
        ) : null}
      </div>

      <div className="window-meter__recommendation">
        <span>
          {t("window.recommended")} {formatPercent(recommendation.recommendedUtilization, t("common.noData"))}
        </span>
        <small className="window-meter__recommendation-text">
          {highlightPercentages(recommendationText)}
        </small>
      </div>

      <div className="window-meter__meta">
        <span>{t("common.ends")} {formatDateTime(window.resetsAt, locale, t("common.unknown"), timeZone)}</span>
        <span>{formatCountdown(window.remainingSeconds, t)}</span>
      </div>

      {hasStats ? (
        <div className="window-meter__stats">
          <span>{t("account.windowRequests")} {formatCompactNumber(window.stats?.requests, locale)}</span>
          <span>{t("account.windowTokens")} {formatCompactNumber(window.stats?.tokens, locale)}</span>
          <span>{formatMoney(window.stats?.cost)}</span>
        </div>
      ) : null}
    </section>
  );
}

function highlightPercentages(text: string) {
  return text.split(/(\d+(?:\.\d+)?%)/g).map((part, index) =>
    /^\d+(?:\.\d+)?%$/.test(part) ? (
      <strong key={`${index}-${part}`}>{part}</strong>
    ) : part
  );
}

function getElapsedDotPositions(elapsedValue: number): number[] {
  if (elapsedValue <= 0) return [];

  const positions = [elapsedValue];
  for (
    let position = elapsedValue - ELAPSED_DOT_STEP;
    position >= 0;
    position -= ELAPSED_DOT_STEP
  ) {
    positions.unshift(Math.round(position * 10) / 10);
  }
  return positions;
}

function formatRecommendationText(
  recommendation: ReturnType<typeof computeForecastRecommendation>,
  t: TFunction
): string {
  const elapsed = formatPercent(
    recommendation.timeProgressUtilization,
    t("common.noData")
  );
  const recommended = formatPercent(
    recommendation.recommendedUtilization,
    t("common.noData")
  );
  const template = t(recommendation.forecastApplied
    ? "window.recommendationForecast"
    : "window.recommendationBaseline");
  return template
    .replace("{elapsed}", elapsed)
    .replace("{recommended}", recommended);
}
