import type { PanelAccountStatus } from "@/lib/types";

type SortableAccount = Pick<
  PanelAccountStatus,
  "id" | "health" | "status" | "schedulable" | "permanentCredits"
> & {
  platform?: string;
  platformRank?: number;
};

function accountRank(account: SortableAccount): number {
  switch (account.health) {
    case "ok":
      return 0;
    case "warning":
      return 1;
    case "exhausted": {
      const { permanentCredits } = account;
      const hasCredits = permanentCredits.supported && (permanentCredits.unlimited || (permanentCredits.balance ?? 0) > 0);
      return account.status === "active" && account.schedulable && hasCredits ? 2 : 3;
    }
    case "unavailable":
      return 4;
  }
}

export function resolvePlatformRank(
  platform: string | undefined,
  platformOrder: readonly string[] | undefined
): number {
  if (!platformOrder || platformOrder.length === 0) return 0;
  const normalized = platform?.trim().toLowerCase() ?? "";
  if (!normalized) return platformOrder.length;
  const index = platformOrder.indexOf(normalized);
  return index === -1 ? platformOrder.length : index;
}

export function compareAccountCards(
  a: SortableAccount,
  b: SortableAccount,
  platformOrder?: readonly string[]
): number {
  const rankDiff = accountRank(a) - accountRank(b);
  if (rankDiff !== 0) return rankDiff;

  const aPlatformRank = platformOrder
    ? resolvePlatformRank(a.platform, platformOrder)
    : (a.platformRank ?? 0);
  const bPlatformRank = platformOrder
    ? resolvePlatformRank(b.platform, platformOrder)
    : (b.platformRank ?? 0);
  if (aPlatformRank !== bPlatformRank) return aPlatformRank - bPlatformRank;

  return b.id - a.id;
}
