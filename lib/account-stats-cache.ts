import { ConfigError, getServerConfig } from "@/lib/env";
import { Sub2APIClient } from "@/lib/sub2api";
import type { Sub2APIAccountStats, Sub2APIAccountUsageStats } from "@/lib/types";

const statsTtlMs = 30 * 60 * 1000;

export function createAccountStatsCache(now = () => performance.now()) {
  const entries = new Map<number, { totals: Sub2APIAccountStats; expiresAt: number }>();
  let started = false;

  function read(id: number): Sub2APIAccountStats | null {
    const entry = entries.get(id);
    return entry && now() < entry.expiresAt ? entry.totals : null;
  }

  function start(ids: readonly number[], fetchStats: (id: number) => Promise<Sub2APIAccountUsageStats>) {
    if (started || ids.length === 0) return;
    started = true;
    let refreshing = false;

    async function refresh() {
      if (refreshing) return;
      refreshing = true;
      let failures = 0;
      try {
        // Serialize heavy database requests and accept updates per account.
        for (const id of ids) {
          const requestedAt = now();
          try {
            const { summary } = await fetchStats(id);
            if (!summary) {
              failures++;
              continue;
            }
            entries.set(id, {
              expiresAt: requestedAt + statsTtlMs,
              totals: {
                requests: summary.total_requests,
                tokens: summary.total_tokens,
                cost: summary.total_cost,
                standard_cost: summary.total_standard_cost,
                user_cost: summary.total_user_cost
              }
            });
          } catch {
            failures++;
          }
        }
        if (failures > 0) console.warn(`[account-stats] refresh failed for ${failures}/${ids.length} accounts`);
      } finally {
        refreshing = false;
      }
    }

    setInterval(() => void refresh(), statsTtlMs).unref();
    void refresh();
  }

  return { read, start };
}

// Next.js can bundle the instrumentation hook and the route separately.
const shared = globalThis as typeof globalThis & {
  sub2apiAccountStatsCache?: ReturnType<typeof createAccountStatsCache>;
};
const cache = shared.sub2apiAccountStatsCache ??= createAccountStatsCache();

export function readAccountStats(id: number): Sub2APIAccountStats | null {
  return cache.read(id);
}

export function startAccountStatsRefresh() {
  try {
    const config = getServerConfig();
    const client = new Sub2APIClient(config);
    cache.start(config.accountIds, (id) => client.getAccountStats(id));
  } catch (error) {
    if (!(error instanceof ConfigError)) throw error;
    console.warn("[account-stats] refresh disabled because server configuration is incomplete");
  }
}
