import type { PanelAccountStatus } from "@/lib/types";

type SortableAccount = Pick<PanelAccountStatus, "id" | "health" | "status" | "schedulable" | "permanentCredits">;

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

export function compareAccountCards(a: SortableAccount, b: SortableAccount): number {
  return accountRank(a) - accountRank(b) || b.id - a.id;
}
