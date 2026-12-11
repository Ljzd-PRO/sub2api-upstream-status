import type { RouteStatusNode, RouteStatusPayload, RouteStatusSnapshot, RouteWithdrawal } from "@/lib/types";

export const routeStatusRefreshIntervalSeconds = 60;

const retryIntervalMs = 10_000;
const maxSnapshotAgeMs = 120_000;

function asObject(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : undefined;
}

function date(value: unknown): string | null {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}T/.test(value) || value.startsWith("0001-")) {
    return null;
  }
  return Number.isFinite(Date.parse(value)) ? value : null;
}

function quantity(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : null;
}

function countryCode(value: unknown): string | null {
  return typeof value === "string" && /^[A-Z]{2}$/.test(value) ? value : null;
}

function parseNode(raw: unknown): RouteStatusNode | null {
  const node = asObject(raw);
  if (!node || typeof node.id !== "string" || !/^[a-z0-9][a-z0-9-]{0,53}$/i.test(node.id)) return null;

  const window = asObject(node.window);
  let condition: RouteStatusNode["condition"] = "unknown";
  if (node.power === "running") condition = "up";
  if (node.network === "throttled") condition = "throttled";
  if (node.collection_status === "offline") condition = "collection_offline";
  if (node.power === "stopped") condition = "down";
  const quotaGb = quantity(node.quota_gb);
  const usedGb = quantity(node.used_gb);
  const remainingGb = quantity(node.remaining_gb);
  const resetAt = date(window?.end);

  return {
    id: node.id,
    countryCode: countryCode(node.country_code),
    provider: node.provider === "hncloud" ? "HNCLOUD" : node.provider === "rfchost" ? "RFCHOST" : null,
    condition,
    quotaGb: quotaGb !== null && quotaGb > 0 ? quotaGb : null,
    usedGb,
    remainingGb,
    meteringStale: node.quality === "stale",
    resetAt,
    resetEstimated: resetAt !== null && window?.source !== "provider" && window?.source !== "vnstat_month_rotate",
    resetPending: ["reset_pending", "reset_candidate", "reset_overdue"].some(
      (state) => state === node.reset_condition
    )
  };
}

function getWithdrawals(paused: unknown, knownNodeIds: Set<string>, published: string[]): RouteWithdrawal[] {
  const withdrawals: RouteWithdrawal[] = [];
  for (const [nodeId, reason] of Object.entries(asObject(paused) ?? {})) {
    if (!knownNodeIds.has(nodeId) || published.includes(nodeId)) continue;
    switch (reason) {
      case "health_failure":
      case "ssh_unreachable":
        withdrawals.push({ nodeId, status: "unavailable" });
        break;
      case "budget_imbalance":
      case "budget_protection":
        withdrawals.push({ nodeId, status: "partially_unavailable" });
        break;
    }
  }
  return withdrawals;
}

export function normalizeRouteStatus(value: unknown): RouteStatusSnapshot {
  const raw = asObject(value);
  const updatedAt = date(raw?.generated_at);
  if (!updatedAt || !raw || !Array.isArray(raw.nodes) || !Array.isArray(raw.domains)) {
    throw new Error("Invalid route controller snapshot");
  }

  const nodes = [...new Map(raw.nodes.slice(0, 32).map(parseNode)
    .filter((node) => node !== null).map((node) => [node.id, node])).values()];
  const knownNodeIds = new Set(nodes.map(({ id }) => id));
  const domains: RouteStatusSnapshot["domains"] = [];
  for (const item of raw.domains.slice(0, 32)) {
    const domain = asObject(item);
    if (!domain || typeof domain.name !== "string" || domain.name.length > 253 ||
        !/^[\da-z-]+(?:\.[\da-z-]+)+$/i.test(domain.name)) continue;

    const records = (Array.isArray(domain.records) ? domain.records : [])
      .map(asObject).filter((record) => typeof record?.proxied === "boolean");
    const proxied = records.some((record) => record?.proxied === true);
    const direct = records.some((record) => record?.proxied === false);
    const ttls = records.map((record) => quantity(record?.effective_ttl));
    const uniqueTtls = [...new Set(ttls)];
    const ttl = uniqueTtls.length === 1 ? uniqueTtls[0] : null;
    const reportedNodes: unknown[] = Array.isArray(domain.published_nodes) ? domain.published_nodes : [];
    const nodeIds = [...new Set(reportedNodes.slice(0, 32)
      .filter((id): id is string => typeof id === "string" && knownNodeIds.has(id)))];
    let status: RouteStatusSnapshot["domains"][number]["status"];
    if (domain.condition === "dns_read_failed") status = "readFailed";
    if (domain.condition === "dns_reconciliation_pending" || domain.condition === "additions_verified") status = "syncing";
    if (domain.condition === "manual_dns_drift" || domain.condition === "unmanaged_record_conflict") status = "conflict";
    const stale = status !== undefined;
    domains.push({
      name: domain.name,
      routing: proxied ? direct ? "mixed" : "proxied" : direct ? "direct" : "unknown",
      nodeIds,
      withdrawn: stale || !Array.isArray(domain.published_nodes) ? [] : getWithdrawals(domain.paused, knownNodeIds, nodeIds),
      originCountryCode: countryCode(domain.origin_country_code),
      originPublished: domain.origin_published === true,
      ttlSeconds: ttl !== null && Number.isSafeInteger(ttl) && ttl > 0 ? ttl : null,
      stale,
      ...(status ? { status } : {})
    });
  }

  if ((raw.nodes.length > 0 && nodes.length === 0) || (raw.domains.length > 0 && domains.length === 0)) {
    throw new Error("Invalid route controller entries");
  }
  return { updatedAt, nodes, domains };
}

export function getRouteStatusEndpoint(value = process.env.DNS_BUDGET_STATUS_URL): URL | null {
  if (!value?.trim()) return null;
  const url = new URL(value.trim());
  if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || url.hash) {
    throw new Error("Invalid DNS budget status URL");
  }
  return url;
}

export function filterRouteStatusDomains(snapshot: RouteStatusSnapshot | null, value: string | undefined) {
  if (!snapshot) return snapshot;
  const names = value?.match(/[^,\s]+/g);
  if (!names) return snapshot;

  const allowed = new Set(names.map((name) => name.toLowerCase().replace(/\.$/, "")));
  return {
    ...snapshot,
    domains: snapshot.domains.filter(({ name }) => allowed.has(name.toLowerCase()))
  };
}

export function createRouteStatusCache(
  endpoint: URL,
  fetchImpl: typeof fetch = fetch,
  now = Date.now
) {
  let snapshot: RouteStatusSnapshot | null = null;
  let lastAttempt = -Infinity;
  let failed = false;
  let pending: Promise<RouteStatusPayload> | null = null;

  function result(): RouteStatusPayload {
    return {
      enabled: true,
      refreshIntervalSeconds: routeStatusRefreshIntervalSeconds,
      snapshot,
      stale: snapshot !== null && (failed || now() - Date.parse(snapshot.updatedAt) > maxSnapshotAgeMs)
    };
  }

  return function getStatus(): Promise<RouteStatusPayload> {
    if (pending) return pending;
    if (now() - lastAttempt < retryIntervalMs) return Promise.resolve(result());

    lastAttempt = now();
    pending = (async () => {
      try {
        const response = await fetchImpl(endpoint, {
          cache: "no-store",
          redirect: "error",
          headers: { Accept: "application/json" },
          signal: AbortSignal.timeout(4_000)
        });
        if (!response.ok) throw new Error("Route controller unavailable");
        snapshot = normalizeRouteStatus(await response.json());
        failed = false;
      } catch {
        failed = true;
      }
      return result();
    })().finally(() => { pending = null; });
    return pending;
  };
}
