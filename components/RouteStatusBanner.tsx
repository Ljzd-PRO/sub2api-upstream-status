"use client";

import { CalendarClock, ChevronDown, Network, Server, Unplug } from "lucide-react";

import { formatDateTime } from "@/lib/format";
import type { AppLocale, TFunction } from "@/lib/i18n";
import type { RouteStatusNode, RouteStatusPayload } from "@/lib/types";

interface RouteStatusBannerProps {
  data: RouteStatusPayload | null;
  locale: AppLocale;
  timeZone: string;
  t: TFunction;
}

export function RouteStatusBanner({ data, locale, timeZone, t }: RouteStatusBannerProps) {
  if (!data?.enabled) return null;

  const snapshot = data.snapshot;
  const countries = new Map(snapshot?.nodes.map((node) => [node.id, node.countryCode] as const));
  const unavailable = !snapshot || (snapshot.nodes.length === 0 && snapshot.domains.length === 0);
  const WarningIcon = unavailable ? Unplug : Network;
  const domains = snapshot?.domains ?? [];
  const published = !data.stale && domains.length > 0 &&
    domains.every((domain) => !domain.stale && domain.routing !== "unknown")
    ? new Set(domains.flatMap((domain) => domain.nodeIds))
    : null;

  return (
    <details
      className="route-status"
      data-stale={data.stale || undefined}
      aria-labelledby="route-status-title"
    >
      <summary className="route-status__header">
        <span className="route-status__heading">
          <span className="route-status__icon"><WarningIcon size={19} aria-hidden /></span>
          <span className="route-status__title" id="route-status-title">{t("route.title")}</span>
        </span>
        {unavailable ? (
          <span className="route-status__summary">{t("route.unavailable")}</span>
        ) : (
          <RouteSummary nodes={snapshot.nodes} published={published?.size} locale={locale} t={t} />
        )}
        <span className="route-status__summary-end">
          {data.stale ? <strong className="route-status__stale">{t("route.stale")}</strong> : null}
          <ChevronDown className="route-status__chevron" size={17} aria-hidden />
        </span>
      </summary>

      {unavailable ? <p className="route-status__empty">{t("route.unavailable")}</p> : null}

      {snapshot && snapshot.nodes.length > 0 ? (
        <div className="route-status__nodes">
          {snapshot.nodes.map((node) => (
            <RouteNode key={node.id} node={node} published={published?.has(node.id)} locale={locale} timeZone={timeZone} t={t} />
          ))}
        </div>
      ) : null}

      {snapshot && snapshot.domains.length > 0 ? (
        <div className="route-status__dns">
          <span className="route-status__dns-title">{t("route.dns")}</span>
          <ul className="route-status__domains">
            {snapshot.domains.map((domain) => {
              const nodeNames = domain.nodeIds
                .map((id) => withCountryFlag(formatNodeName(id), countries.get(id)))
                .join(" / ");
              const routing = domain.routing === "direct"
                ? (nodeNames ? "relay" : domain.originPublished ? "origin" : "unknown")
                : domain.routing;
              const origin = withCountryFlag(t("route.dns.origin"), domain.originCountryCode);
              const routingText = routing === "relay"
                ? nodeNames
                : routing === "origin" ? origin : t(`route.dns.${routing}`);
              const showOrigin = (routing === "relay" && domain.originCountryCode) ||
                (routing === "proxied" && domain.originPublished);
              return (
                <li key={domain.name} className="route-domain">
                  <strong>{domain.name}</strong>
                  <strong>{routingText}{showOrigin ? ` → ${origin}` : null}</strong>
                  {domain.status ? (
                    <span className="route-domain__stale">{t(`route.dnsStatus.${domain.status}`)}</span>
                  ) : null}
                  {domain.withdrawn?.map(({ nodeId, status }) => (
                    <span className="route-domain__withdrawal" data-tone={status} key={nodeId}>
                      {withCountryFlag(formatNodeName(nodeId), countries.get(nodeId))}
                      {" · "}{t(`route.withdrawal.${status}`)}
                    </span>
                  ))}
                </li>
              );
            })}
          </ul>
        </div>
      ) : null}
      <p className="route-status__note">{t("route.note")}</p>
    </details>
  );
}

function RouteSummary({ nodes, published, locale, t }: {
  nodes: RouteStatusNode[];
  published: number | undefined;
  locale: AppLocale;
  t: TFunction;
}) {
  let covered = 0;
  let usedGb = 0;
  let quotaGb = 0;
  let meteringStale = false;
  for (const node of nodes) {
    if (node.usedGb === null || node.quotaGb === null) continue;
    covered += 1;
    usedGb += node.usedGb;
    quotaGb += node.quotaGb;
    meteringStale ||= node.meteringStale;
  }
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });

  return (
    <span className="route-status__summary">
      <strong>{number.format(nodes.length)} {t(nodes.length === 1 ? "route.summaryNode" : "route.summaryNodes")}</strong>
      {published === undefined ? null : (
        <span className="route-status__summary-count" data-tone="up">
          {t("route.dnsPublished")} {number.format(published)}
        </span>
      )}
      {covered > 0 ? (
        <span className="route-status__summary-traffic">
          {t("route.usage")} <strong>{number.format(usedGb)} / {number.format(quotaGb)} GB</strong>
          {covered < nodes.length ? ` · ${t("route.summaryCoverage")} ${number.format(covered)}/${number.format(nodes.length)}` : null}
          {meteringStale ? ` · ${t("route.summaryMeteringStale")}` : null}
        </span>
      ) : null}
    </span>
  );
}

function formatNodeName(id: string): string {
  if (id === "hk-1") return "HN-HK 1";
  if (id === "hk-2") return "HN-HK 2";
  return /^hk-\d+$/.test(id) ? id.replace("hk-", "HK ") : id;
}

function withCountryFlag(label: string, code: string | null | undefined): string {
  if (!code) return label;
  const flag = String.fromCodePoint(...Array.from(code, (letter) => 0x1f1e6 + letter.charCodeAt(0) - 65));
  return `${flag} ${label}`;
}

function RouteNode({ node, published, locale, timeZone, t }: {
  node: RouteStatusNode;
  published: boolean | undefined;
  locale: AppLocale;
  timeZone: string;
  t: TFunction;
}) {
  const name = formatNodeName(node.id);
  const usage = node.usedGb !== null && node.quotaGb !== null
    ? node.usedGb / node.quotaGb
    : null;
  const publicationLabel = node.condition === "up" && published !== undefined
    ? published ? "route.dnsPublished" : "route.dnsNotPublished"
    : `route.node.${node.condition}` as const;
  const ratio = usage === null ? null : Math.min(usage, 1);
  const trafficTone = ratio === null ? "unknown" : ratio >= 1 ? "down" : ratio >= 0.8 ? "throttled" : "up";
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const percent = new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 });

  return (
    <article className="route-node" aria-label={name}>
      <div className="route-node__header">
        <div className="route-node__name">
          <Server size={17} aria-hidden />
          <h3>{withCountryFlag(name, node.countryCode)}</h3>
          {node.provider ? <span>{node.provider}</span> : null}
        </div>
        <span className="route-node__condition" data-tone={publicationLabel === "route.dnsNotPublished" ? "unknown" : node.condition}>
          <i aria-hidden />
          {t(publicationLabel)}
        </span>
      </div>

      <div className="route-node__traffic" data-tone={trafficTone}>
        <div className="route-node__traffic-detail">
          <span>{t("route.usage")}</span>
          {node.meteringStale ? <span className="route-node__metering-stale">{t("route.stale")}</span> : null}
          {node.usedGb !== null && node.quotaGb !== null ? (
            <strong><b>{number.format(node.usedGb)}</b> / {number.format(node.quotaGb)} GB</strong>
          ) : <strong>{t("common.noData")}</strong>}
          {usage !== null ? <span className="route-node__percent">{percent.format(usage)}</span> : null}
        </div>
        {ratio !== null ? (
          <div
            className="route-node__meter"
            role="meter"
            aria-label={`${name} ${t("route.usage")}`}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round(ratio * 100)}
            aria-valuetext={percent.format(usage!)}
          >
            <span style={{ width: `${ratio * 100}%` }} />
          </div>
        ) : <div className="route-node__meter" aria-hidden />}
      </div>

      <div className="route-node__footer">
        <span>
          {t("route.remaining")}{" "}
          <strong>{node.remainingGb === null ? t("common.unknown") : `${number.format(node.remainingGb)} GB`}</strong>
        </span>
        <span className="route-node__reset">
          <CalendarClock size={14} aria-hidden />
          {node.resetPending ? t("route.resetPending") : <>
            {t(node.resetEstimated ? "route.resetEstimated" : "route.reset")}
            {" "}
            {node.resetAt ? (
              <time dateTime={node.resetAt}>
                {formatDateTime(node.resetAt, locale, t("common.unknown"), timeZone)}
              </time>
            ) : t("common.unknown")}
          </>}
        </span>
      </div>
    </article>
  );
}
