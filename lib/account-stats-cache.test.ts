import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { createAccountStatsCache } from "@/lib/account-stats-cache";
import type { Sub2APIAccountUsageStats } from "@/lib/types";

const interval = 30 * 60 * 1000;
const stats = { summary: { total_requests: 158, total_tokens: 7_900_000 } };

describe("background account statistics cache", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("never fetches on a read, including while empty or expired", async () => {
    const cache = createAccountStatsCache(Date.now);
    const fetchStats = vi.fn<(id: number) => Promise<Sub2APIAccountUsageStats>>();
    let completeRefresh!: (payload: Sub2APIAccountUsageStats) => void;
    fetchStats.mockResolvedValueOnce(stats).mockImplementationOnce(() => new Promise((resolve) => {
      completeRefresh = resolve;
    }));

    expect(cache.read(1)).toBeNull();
    expect(fetchStats).not.toHaveBeenCalled();

    cache.start([1], fetchStats);
    await vi.advanceTimersByTimeAsync(0);
    expect(cache.read(1)).toMatchObject({ requests: 158, tokens: 7_900_000 });

    await vi.advanceTimersByTimeAsync(interval - 1);
    expect(cache.read(1)).not.toBeNull();
    expect(fetchStats).toHaveBeenCalledTimes(1);

    await vi.advanceTimersByTimeAsync(1);
    expect(cache.read(1)).toBeNull();
    expect(cache.read(1)).toBeNull();
    expect(cache.read(999)).toBeNull();
    expect(fetchStats).toHaveBeenCalledTimes(2);

    completeRefresh({ summary: { total_requests: 159 } });
    await vi.advanceTimersByTimeAsync(0);
    expect(cache.read(1)).toMatchObject({ requests: 159 });
  });

  it("starts only one worker and never overlaps database requests", async () => {
    const cache = createAccountStatsCache(Date.now);
    let completeFirst!: (payload: Sub2APIAccountUsageStats) => void;
    const fetchStats = vi.fn<(id: number) => Promise<Sub2APIAccountUsageStats>>()
      .mockImplementationOnce(() => new Promise((resolve) => { completeFirst = resolve; }))
      .mockResolvedValue(stats);
    cache.start([1, 2], fetchStats);
    cache.start([1, 2], fetchStats);

    await vi.advanceTimersByTimeAsync(interval);
    expect(fetchStats.mock.calls).toEqual([[1]]);
    completeFirst(stats);
    await vi.advanceTimersByTimeAsync(0);
    expect(fetchStats.mock.calls).toEqual([[1], [2]]);
    expect(cache.read(1)).toBeNull();
    expect(cache.read(2)).not.toBeNull();
  });

  it("keeps serving independently refreshed accounts when another request fails", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      const cache = createAccountStatsCache(Date.now);
      const fetchStats = vi.fn<(id: number) => Promise<Sub2APIAccountUsageStats>>()
        .mockResolvedValueOnce(stats)
        .mockResolvedValueOnce(stats)
        .mockRejectedValueOnce(new Error("temporarily unavailable"))
        .mockResolvedValue(stats);
      cache.start([1, 2], fetchStats);
      await vi.advanceTimersByTimeAsync(0);
      await vi.advanceTimersByTimeAsync(interval);

      expect(cache.read(1)).toBeNull();
      expect(cache.read(2)).toMatchObject({ requests: 158 });
      expect(fetchStats.mock.calls).toEqual([[1], [2], [1], [2]]);
      expect(warn).toHaveBeenCalledWith("[account-stats] refresh failed for 1/2 accounts");
    } finally {
      warn.mockRestore();
    }
  });
});
