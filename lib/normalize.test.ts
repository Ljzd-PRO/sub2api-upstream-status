import { describe, expect, it } from "vitest";

import { parseAccountIds } from "@/lib/env";
import { computeForecastRecommendation } from "@/lib/codex-reset-recommendation";
import {
  buildAccountUsageFromExtra,
  buildOpenAIUsageFromExtra,
  buildSummary,
  normalizeAccount,
  normalizePlanType,
  normalizePermanentCredits,
  normalizeResetCredits,
  shouldFetchActiveUsage,
  shouldFetchPassiveUsage
} from "@/lib/normalize";
import type { CodexResetForecastPayload, Sub2APIAccount } from "@/lib/types";

const now = new Date("2026-03-16T12:00:00Z");

function baseAccount(overrides: Partial<Sub2APIAccount> = {}): Sub2APIAccount {
  return {
    id: 40,
    name: "codex@example.com",
    platform: "openai",
    type: "oauth",
    status: "active",
    schedulable: true,
    updated_at: "2026-03-16T11:58:00Z",
    ...overrides
  };
}

describe("parseAccountIds", () => {
  it("keeps valid unique positive IDs in order", () => {
    expect(parseAccountIds("40, 39 39 nope 0 52")).toEqual([40, 39, 52]);
  });
});

describe("buildOpenAIUsageFromExtra", () => {
  it("normalizes Codex 5h and 7d snapshots from account extra", () => {
    const usage = buildOpenAIUsageFromExtra(
      baseAccount({
        extra: {
          codex_5h_used_percent: 12.5,
          codex_5h_reset_at: "2026-03-16T14:00:00Z",
          codex_5h_requests: 158,
          codex_5h_tokens: 7900000,
          codex_7d_used_percent: "34",
          codex_7d_reset_after_seconds: 86400,
          codex_7d_requests: "420",
          codex_7d_total_tokens: "12500000",
          codex_usage_updated_at: "2026-03-16T11:00:00Z"
        }
      }),
      now
    );

    expect(usage?.five_hour?.utilization).toBe(12.5);
    expect(usage?.five_hour?.resets_at).toBe("2026-03-16T14:00:00.000Z");
    expect(usage?.five_hour?.window_stats).toMatchObject({ requests: 158, tokens: 7900000 });
    expect(usage?.seven_day?.utilization).toBe(34);
    expect(usage?.seven_day?.resets_at).toBe("2026-03-17T11:00:00.000Z");
    expect(usage?.seven_day?.window_stats).toMatchObject({ requests: 420, tokens: 12500000 });
  });

  it("zeros an expired Codex window", () => {
    const usage = buildOpenAIUsageFromExtra(
      baseAccount({
        extra: {
          codex_5h_used_percent: 88,
          codex_5h_reset_at: "2026-03-16T10:00:00Z"
        }
      }),
      now
    );

    expect(usage?.five_hour?.utilization).toBe(0);
    expect(usage?.five_hour?.remaining_seconds).toBe(0);
  });
});

describe("normalizePermanentCredits", () => {
  it("exposes decimal credits from the live quota without confusing them with resets", () => {
    const status = normalizeAccount(baseAccount(), null, null, now, null, {
      credits: { balance: "31986.9135760000", has_credits: true, unlimited: false },
      rate_limit_reset_credits: { available_count: 1 }
    });

    expect(status.permanentCredits).toEqual({
      supported: true, balance: 31986.913576, unlimited: false
    });
    expect(status.resetCredits.availableCount).toBe(1);
  });

  it("uses the cached credits snapshot when live credits are unavailable", () => {
    expect(normalizePermanentCredits(baseAccount({
      extra: { codex_credits_snapshot: { credits: { balance: "44258.6265935000", unlimited: false } } }
    }), null)).toEqual({ supported: true, balance: 44258.6265935, unlimited: false });
  });

  it("keeps a fresh zero instead of restoring an older cached balance", () => {
    expect(normalizePermanentCredits(baseAccount({
      extra: { codex_credits_snapshot: { credits: { balance: "500", unlimited: true } } }
    }), { credits: { balance: "0", has_credits: false, unlimited: false } }))
      .toEqual({ supported: true, balance: 0, unlimited: false });
  });

  it("preserves unlimited credits without requiring a numeric balance", () => {
    expect(normalizePermanentCredits(baseAccount(), { credits: { unlimited: true } }))
      .toEqual({ supported: true, balance: null, unlimited: true });
  });

  it.each([null, "", "invalid", "Infinity", Number.NaN])("keeps missing or invalid balance %s unknown", (balance) => {
    expect(normalizePermanentCredits(baseAccount(), { credits: { balance } }).balance).toBeNull();
  });

  it("clamps negative credits to zero", () => {
    expect(normalizePermanentCredits(baseAccount(), { credits: { balance: -1 } }).balance).toBe(0);
  });

  it("keeps absent credits unknown and hides them for unsupported accounts", () => {
    expect(normalizePermanentCredits(baseAccount(), null))
      .toEqual({ supported: true, balance: null, unlimited: false });
    expect(normalizePermanentCredits(baseAccount({ platform: "anthropic" }), { credits: { balance: 50 } }))
      .toEqual({ supported: false, balance: null, unlimited: false });
    expect(normalizePermanentCredits(baseAccount({ type: "apikey" }), { credits: { balance: 50 } }))
      .toEqual({ supported: false, balance: null, unlimited: false });
  });
});

describe("normalizeAccount", () => {
  it("marks high usage as warning and exposes window states", () => {
    const account = baseAccount({
      extra: {
        codex_5h_used_percent: 50,
        codex_5h_reset_at: "2026-03-16T14:00:00Z",
        codex_7d_used_percent: 91,
        codex_7d_reset_at: "2026-03-20T14:00:00Z"
      }
    });
    const status = normalizeAccount(account, buildOpenAIUsageFromExtra(account, now), null, now);

    expect(status.health).toBe("warning");
    expect(status.windows.fiveHour.recommendedUtilization).toBe(60);
    expect(status.windows.sevenDay.recommendedUtilization).toBe(41.7);
    expect(status.windows.sevenDay.state).toBe("danger");
  });

  it("zeros recommended usage for expired windows", () => {
    const account = baseAccount({
      extra: {
        codex_5h_used_percent: 88,
        codex_5h_reset_at: "2026-03-16T10:00:00Z"
      }
    });
    const status = normalizeAccount(account, buildOpenAIUsageFromExtra(account, now), null, now);

    expect(status.windows.fiveHour.utilization).toBe(0);
    expect(status.windows.fiveHour.recommendedUtilization).toBe(0);
  });

  it("marks future rate limits as exhausted", () => {
    const account = baseAccount({
      rate_limit_reset_at: "2026-03-16T13:00:00Z"
    });
    const status = normalizeAccount(account, null, null, now);

    expect(status.health).toBe("exhausted");
    expect(status.healthReason).toBe("rate limited");
    expect(status.rateLimitResetAt).toBe("2026-03-16T13:00:00Z");
  });

  it.each([
    ["OpenAI expired", "openai", "2026-03-16T10:00:00Z"],
    ["Kimi expired", "kimi", "2026-03-16T18:59:59+08:00"],
    ["at the reset time", "openai", now.toISOString()],
    ["invalid", "openai", "invalid"]
  ])("hides %s rate-limit timestamps", (_label, platform, rate_limit_reset_at) => {
    const account = baseAccount({ platform, rate_limit_reset_at });
    const status = normalizeAccount(account, null, null, now);

    expect(status.rateLimitResetAt).toBeNull();
    expect(status.health).toBe("ok");
  });

  it("uses passive usage only for Anthropic OAuth and setup-token accounts", () => {
    expect(shouldFetchPassiveUsage(baseAccount({ platform: "anthropic", type: "oauth" }))).toBe(true);
    expect(shouldFetchPassiveUsage(baseAccount({ platform: "anthropic", type: "setup-token" }))).toBe(true);
    expect(shouldFetchPassiveUsage(baseAccount({ platform: "openai", type: "oauth" }))).toBe(false);
  });

  it("uses active usage for OpenAI OAuth accounts", () => {
    expect(shouldFetchActiveUsage(baseAccount({ platform: "openai", type: "oauth" }))).toBe(true);
    expect(shouldFetchActiveUsage(baseAccount({ platform: "openai", type: "apikey" }))).toBe(false);
    expect(shouldFetchActiveUsage(baseAccount({ platform: "anthropic", type: "oauth" }))).toBe(false);
  });

  it("normalizes available OpenAI reset credits", () => {
    expect(
      normalizeResetCredits(baseAccount(), {
        rate_limit_reset_credits: {
          available_count: 3,
          credits: [
            { expires_at: "2026-03-22T12:00:00Z" },
            { expires_at: "invalid" },
            { expires_at: "2026-03-15T12:00:00Z" },
            { expires_at: "2026-03-18T12:00:00Z" }
          ]
        }
      }, now)
    ).toEqual({
      supported: true,
      availableCount: 3,
      nearestExpiresAt: "2026-03-18T12:00:00.000Z"
    });
  });

  it("exposes the plan type from the existing OpenAI quota response", () => {
    const status = normalizeAccount(
      baseAccount(),
      null,
      null,
      now,
      null,
      { plan_type: "ChatGPT_Pro" }
    );

    expect(status.planType).toBe("pro");
  });

  it("falls back to cached account quota metadata when the live quota query fails", () => {
    const account = baseAccount({
      credentials: { plan_type: "ChatGPT_Pro" },
      extra: {
        codex_reset_credit_snapshot: {
          available_count: "3",
          credits: [{ expires_at: "2026-03-20T08:30:00Z" }]
        }
      }
    });
    const status = normalizeAccount(account, null, null, now, null, null);

    expect(status.planType).toBe("pro");
    expect(status.resetCredits).toEqual({
      supported: true,
      availableCount: 3,
      nearestExpiresAt: "2026-03-20T08:30:00.000Z"
    });
  });

  it("keeps forecast weighting active when the plan comes from account metadata", () => {
    const account = baseAccount({
      credentials: { plan_type: "pro" },
      extra: {
        codex_7d_used_percent: 48,
        codex_7d_reset_at: "2026-03-20T12:00:00Z"
      }
    });
    const status = normalizeAccount(
      account,
      buildOpenAIUsageFromExtra(account, now),
      null,
      now
    );
    const recommendation = computeForecastRecommendation(
      status.windows.sevenDay,
      status.planType,
      resetForecast(),
      now.getTime()
    );

    expect(recommendation.forecastApplied).toBe(true);
    expect(recommendation.recommendedUtilization).toBeGreaterThan(
      recommendation.timeProgressUtilization ?? 0
    );
  });

  it("prefers a fresh quota response over cached account quota metadata", () => {
    const account = baseAccount({
      credentials: { plan_type: "plus" },
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 3,
          credits: [{ expires_at: "2026-03-17T12:00:00Z" }]
        }
      }
    });
    const status = normalizeAccount(account, null, null, now, null, {
      plan_type: "pro",
      rate_limit_reset_credits: {
        available_count: 1,
        credits: [{ expires_at: "2026-03-19T12:00:00Z" }]
      }
    });

    expect(status.planType).toBe("pro");
    expect(status.resetCredits.availableCount).toBe(1);
    expect(status.resetCredits.nearestExpiresAt).toBe("2026-03-19T12:00:00.000Z");
  });

  it("does not expose a cached expiry after the live reset count reaches zero", () => {
    const account = baseAccount({
      extra: {
        codex_reset_credit_snapshot: {
          available_count: 1,
          credits: [{ expires_at: "2026-03-20T12:00:00Z" }]
        }
      }
    });
    const status = normalizeAccount(account, null, null, now, null, {
      rate_limit_reset_credits: { available_count: 0, credits: [] }
    });

    expect(status.resetCredits).toEqual({
      supported: true,
      availableCount: 0,
      nearestExpiresAt: null
    });
  });

  it("keeps reset credits supported when the quota query has no data", () => {
    expect(normalizeResetCredits(baseAccount(), null)).toEqual({
      supported: true,
      availableCount: null,
      nearestExpiresAt: null
    });
  });

  it("hides reset credits for unsupported account types", () => {
    expect(
      normalizeResetCredits(baseAccount({ type: "apikey" }), {
        rate_limit_reset_credits: { available_count: 4 }
      })
    ).toEqual({
      supported: false,
      availableCount: null,
      nearestExpiresAt: null
    });
  });

  it("normalizes today request and token totals", () => {
    const status = normalizeAccount(
      baseAccount(),
      null,
      null,
      now,
      { requests: 12, tokens: 34567, cost: 1.23, standard_cost: 1.5, user_cost: 1.1 }
    );

    expect(status.today).toMatchObject({
      available: true,
      requests: 12,
      tokens: 34567,
      cost: 1.23,
      standardCost: 1.5,
      userCost: 1.1
    });
  });

  it("normalizes concurrency capacity and occupancy", () => {
    const status = normalizeAccount(
      baseAccount({
        concurrency: 8,
        current_concurrency: 6
      }),
      null,
      null,
      now
    );

    expect(status.concurrency).toMatchObject({
      available: true,
      used: 6,
      limit: 8,
      utilization: 75,
      state: "warning"
    });
  });

  it("keeps capacity-only concurrency available without inventing occupancy", () => {
    const status = normalizeAccount(
      baseAccount({
        concurrency: 4
      }),
      null,
      null,
      now
    );

    expect(status.concurrency).toMatchObject({
      available: true,
      used: null,
      limit: 4,
      utilization: null,
      state: "unknown"
    });
  });

  it("aggregates today totals in the summary", () => {
    const first = normalizeAccount(baseAccount({ id: 1 }), null, null, now, { requests: 2, tokens: 100 });
    const second = normalizeAccount(baseAccount({ id: 2 }), null, null, now, { requests: 3, tokens: 250 });

    expect(buildSummary([first, second])).toMatchObject({
      requests: 5,
      tokens: 350
    });
  });

  it("aggregates 5h and 7d window totals separately in the summary", () => {
    const firstUsage = {
      source: "active" as const,
      updated_at: "2026-03-16T11:58:00Z",
      five_hour: {
        utilization: 11,
        resets_at: "2026-03-16T14:00:00Z",
        remaining_seconds: 7200,
        window_stats: { requests: 158, tokens: 7900000 }
      },
      seven_day: {
        utilization: 22,
        resets_at: "2026-03-20T14:00:00Z",
        remaining_seconds: 360000,
        window_stats: { requests: 410, tokens: 12000000 }
      }
    };
    const secondUsage = {
      source: "active" as const,
      updated_at: "2026-03-16T11:58:00Z",
      five_hour: {
        utilization: 5,
        resets_at: "2026-03-16T14:00:00Z",
        remaining_seconds: 7200,
        window_stats: { requests: 2, total_tokens: 1000 }
      },
      seven_day: {
        utilization: 8,
        resets_at: "2026-03-20T14:00:00Z",
        remaining_seconds: 360000,
        window_stats: { requests: 4, tokens: 2000 }
      }
    };
    const first = normalizeAccount(baseAccount({ id: 1 }), firstUsage, null, now);
    const second = normalizeAccount(baseAccount({ id: 2 }), secondUsage, null, now);

    expect(buildSummary([first, second])).toMatchObject({
      fiveHour: {
        availableAccounts: 2,
        requests: 160,
        tokens: 7901000
      },
      sevenDay: {
        availableAccounts: 2,
        requests: 414,
        tokens: 12002000
      }
    });
  });

  it("extracts Kimi 5h and monthly usage from extra with time-based recommendation only", () => {
    const kimiNow = new Date("2026-12-23T12:00:00Z");
    const account = baseAccount({
      id: 18,
      name: "18159299081",
      platform: "kimi",
      type: "apikey",
      credentials: { account_mode: "coding" },
      extra: {
        kimi_5h_used_percent: 20,
        kimi_5h_reset_at: "2026-12-23T14:30:00Z",
        kimi_weekly_used_percent: null,
        kimi_weekly_reset_at: null,
        kimi_monthly_used_percent: 12.5,
        kimi_monthly_reset_at: "2027-01-08T00:00:00Z",
        kimi_usage_updated_at: "2026-12-23T11:55:00Z"
      }
    });

    const usage = buildAccountUsageFromExtra(account, kimiNow);
    const status = normalizeAccount(account, usage, null, kimiNow);

    expect(status.planType).toBe("coding");
    expect(status.updatedAt).toBe("2026-12-23T11:55:00.000Z");
    expect(status.windows.fiveHour.available).toBe(true);
    expect(status.windows.fiveHour.source).toBe("account-extra");
    expect(status.windows.fiveHour.utilization).toBe(20);
    expect(status.windows.fiveHour.recommendedUtilization).toBe(50);
    expect(status.windows.sevenDay.available).toBe(false);
    expect(status.windows.monthly?.available).toBe(true);
    expect(status.windows.monthly?.utilization).toBe(12.5);
    expect(status.windows.monthly?.recommendedUtilization).toBe(50);

    const rec = computeForecastRecommendation(
      status.windows.monthly!,
      status.planType,
      resetForecast(),
      kimiNow.getTime()
    );
    expect(rec.forecastApplied).toBe(false);
    expect(rec.recommendedUtilization).toBe(50);
  });
});

function resetForecast(): CodexResetForecastPayload {
  return {
    enabled: true,
    fetchedAt: now.toISOString(),
    refreshIntervalSeconds: 120,
    stale: false,
    state: "possible",
    probability24h: 0.24,
    probability48h: 0.42,
    lastResetAt: null,
    confidence: "low",
    expectedWindow: {
      startAt: "2026-03-17T12:00:00Z",
      endAt: "2026-03-18T12:00:00Z",
      precision: "horizon"
    },
    scope: { plans: ["all"], windows: ["7d"], uncertain: true },
    agreement: {
      healthySources: 3,
      contributingSources: 1,
      totalSources: 3,
      independentEvidence: 1
    },
    sources: []
  };
}

describe("normalizePlanType", () => {
  it("normalizes known and future plan names without retaining control characters", () => {
    expect(normalizePlanType(" ChatGPT Plus ")).toBe("plus");
    expect(normalizePlanType("future_plan\n")).toBe("future-plan");
    expect(normalizePlanType(null)).toBeNull();
  });
});
