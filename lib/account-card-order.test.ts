import { expect, it } from "vitest";

import { compareAccountCards, resolvePlatformRank } from "@/lib/account-card-order";
import type { PanelAccountStatus } from "@/lib/types";

function account(
  id: number,
  health: PanelAccountStatus["health"],
  balance: number | null,
  {
    unlimited = false,
    schedulable = true,
    status = "active",
    platform = "openai",
    platformRank
  }: {
    unlimited?: boolean;
    schedulable?: boolean;
    status?: string;
    platform?: string;
    platformRank?: number;
  } = {}
) {
  return {
    id,
    health,
    status,
    schedulable,
    platform,
    platformRank,
    permanentCredits: { supported: true, balance, unlimited }
  };
}

it("keeps enabled exhausted accounts with permanent credits just below unexhausted accounts", () => {
  const accounts = [
    account(11, "unavailable", 100, { status: "disabled" }),
    account(10, "exhausted", 2, { schedulable: false }),
    account(9, "exhausted", 0),
    account(8, "exhausted", null),
    account(7, "warning", null),
    account(6, "exhausted", null, { unlimited: true }),
    account(5, "exhausted", 0.5),
    account(1, "ok", null)
  ];
  expect(accounts.sort(compareAccountCards).map(({ id }) => id)).toEqual([1, 7, 6, 5, 10, 9, 8, 11]);
});

it("orders configured platforms within each availability tier without overriding availability rules or fixing unlisted platforms", () => {
  const platformOrder = ["openai"];
  const raw = [
    account(20, "unavailable", null, { platform: "kimi", status: "disabled" }),
    account(12, "unavailable", null, { platform: "openai", status: "disabled" }),
    account(18, "ok", null, { platform: "kimi" }),
    account(4, "ok", null, { platform: "anthropic" }),
    account(1, "ok", null, { platform: "openai" }),
    account(19, "exhausted", null, { platform: "kimi" }),
    account(5, "exhausted", null, { platform: "openai" })
  ].map((item) => ({
    ...item,
    platformRank: resolvePlatformRank(item.platform, platformOrder)
  }));

  // Available OpenAI (1) -> Available unlisted by ID desc (18 kimi, 4 anthropic)
  // -> Exhausted OpenAI (5) -> Exhausted unlisted (19 kimi)
  // -> Unavailable OpenAI (12) -> Unavailable unlisted (20 kimi)
  expect([...raw].sort((a, b) => compareAccountCards(a, b, platformOrder)).map(({ id }) => id)).toEqual([
    1, 18, 4, 5, 19, 12, 20
  ]);
  expect([...raw].sort(compareAccountCards).map(({ id }) => id)).toEqual([
    1, 18, 4, 5, 19, 12, 20
  ]);
});
