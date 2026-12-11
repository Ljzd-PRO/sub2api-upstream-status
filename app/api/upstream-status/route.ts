import { NextResponse } from "next/server";

import { readAccountStats } from "@/lib/account-stats-cache";
import { compareAccountCards, resolvePlatformRank } from "@/lib/account-card-order";
import { ConfigError, getServerConfig } from "@/lib/env";
import {
  buildAccountUsageFromExtra,
  buildSummary,
  normalizeAccount,
  shouldFetchActiveUsage,
  shouldFetchPassiveUsage
} from "@/lib/normalize";
import { readAccountFingerprints } from "@/lib/model-fingerprint";
import { maskAccountName } from "@/lib/privacy";
import { Sub2APIClient } from "@/lib/sub2api";
import type {
  AccountFetchResult,
  PanelPayload,
  Sub2APIOpenAIQuotaUsage,
  Sub2APIUsageInfo
} from "@/lib/types";

export const dynamic = "force-dynamic";
export const revalidate = 0;
export const runtime = "nodejs";

export async function GET() {
  try {
    const config = getServerConfig();
    const client = new Sub2APIClient(config);
    const now = new Date();

    const [results, fingerprints] = await Promise.all([
      Promise.all(config.accountIds.map((id) => fetchAccountStatus(client, id, now, config.maskAccountNames))),
      readAccountFingerprints(config.accountIds)
    ]);

    const accounts = results
      .map((result) => {
        const account = result.account ?? normalizeAccount(
          {
            id: result.id,
            name: `Account ${result.id}`,
            platform: "unknown",
            type: "unknown",
            status: "error",
            schedulable: false,
            error_message: result.error ?? "account unavailable"
          },
          null,
          result.error,
          now
        );
        return {
          ...account,
          fingerprint: fingerprints.get(account.id),
          platformRank: resolvePlatformRank(account.platform, config.platformOrder)
        };
      })
      .sort((a, b) => compareAccountCards(a, b, config.platformOrder));

    const payload: PanelPayload = {
      generatedAt: now.toISOString(),
      refreshIntervalSeconds: config.refreshIntervalSeconds,
      title: config.panelTitle,
      visibleUsageWindows: config.visibleUsageWindows,
      displayPermanentCredits: config.displayPermanentCredits,
      platformOrder: config.platformOrder,
      summary: buildSummary(accounts),
      accounts
    };

    return NextResponse.json(payload, {
      headers: {
        "Cache-Control": "no-store"
      }
    });
  } catch (error) {
    const status = error instanceof ConfigError ? 500 : 502;
    return NextResponse.json(
      {
        error: error instanceof Error ? error.message : "failed to load upstream status"
      },
      { status }
    );
  }
}

async function fetchAccountStatus(
  client: Sub2APIClient,
  id: number,
  now: Date,
  maskName: boolean
): Promise<AccountFetchResult> {
  try {
    const account = await client.getAccount(id);
    const fallbackUsage = buildAccountUsageFromExtra(account, now);
    const quotaPromise: Promise<Sub2APIOpenAIQuotaUsage | null> = shouldFetchActiveUsage(account)
      ? client.getOpenAIQuota(id).catch(() => null)
      : Promise.resolve(null);
    let usage: Sub2APIUsageInfo | null = fallbackUsage;
    let usageError: string | null = null;

    if (shouldFetchActiveUsage(account)) {
      try {
        const activeUsage = await client.getActiveUsage(id);
        usage = { ...activeUsage, source: activeUsage.source ?? "active" };
      } catch (error) {
        usage = fallbackUsage;
        usageError = error instanceof Error ? error.message : "usage request failed";
      }
    } else if (!usage && shouldFetchPassiveUsage(account)) {
      try {
        usage = await client.getPassiveUsage(id);
      } catch (error) {
        usageError = error instanceof Error ? error.message : "usage request failed";
      }
    }

    const openAIQuota = await quotaPromise;

    return {
      id,
      account: normalizeAccount(
        maskName ? maskSub2APIAccountName(account) : account,
        usage,
        usageError,
        now,
        readAccountStats(id),
        openAIQuota
      ),
      error: null
    };
  } catch (error) {
    return {
      id,
      account: null,
      error: error instanceof Error ? error.message : "account request failed"
    };
  }
}

function maskSub2APIAccountName<T extends { name: string }>(account: T): T {
  return {
    ...account,
    name: maskAccountName(account.name)
  };
}
