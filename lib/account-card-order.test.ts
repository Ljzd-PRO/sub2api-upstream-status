import { expect, it } from "vitest";

import { compareAccountCards } from "@/lib/account-card-order";
import type { PanelAccountStatus } from "@/lib/types";

it("keeps enabled exhausted accounts with permanent credits just below unexhausted accounts", () => {
  function account(
    id: number,
    health: PanelAccountStatus["health"],
    balance: number | null,
    { unlimited = false, schedulable = true, status = "active" } = {}
  ) {
    return { id, health, status, schedulable, permanentCredits: { supported: true, balance, unlimited } };
  }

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
