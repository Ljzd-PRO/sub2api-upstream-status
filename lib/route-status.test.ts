import { describe, expect, it, vi } from "vitest";

import {
  createRouteStatusCache,
  filterRouteStatusDomains,
  getRouteStatusEndpoint,
  normalizeRouteStatus
} from "@/lib/route-status";

const updatedAt = "2026-11-21T14:15:00Z";
const input = {
  generated_at: updatedAt,
  nodes: [
    {
      id: "hk-1", country_code: "HK", provider: "hncloud", power: "running", network: "throttled",
      quota_gb: 800, used_gb: 800, remaining_gb: 0, quality: "metered",
      reset_condition: "active", window: { end: "2026-12-12T04:14:35+08:00", source: "provider_dates_purchase_time" },
      health: { "ai.example.test": { known: true, up: true } },
      attention: "internal detail"
    },
    {
      id: "hk-2", country_code: "invalid", power: "running", network: "normal", quota_gb: 600,
      remaining_gb: null, used_gb: null, quality: "stale", reset_condition: "reset_pending",
      window: { end: "0001-01-01T00:00:00Z" }, health: { "ai.example.test": { known: true, up: false } }
    }
  ],
  domains: [
    {
      name: "ai.example.test",
      fallback: "sg_proxied",
      origin_country_code: "SG",
      origin_published: true,
      records: [
        { proxied: true, effective_ttl: 300, value: "192.0.2.20" },
        { proxied: true, effective_ttl: 300, value: "2001:db8::20" }
      ]
    },
    {
      name: "another.example.test", fallback: "earliest_reset", condition: "dns_read_failed",
      published_nodes: ["hk-2", "hk-2", "unknown-node", 42],
      records: [{ proxied: false, effective_ttl: 60 }]
    }
  ]
};

describe("DNS budget controller snapshots", () => {
  it("keeps the configured RFCHOST alias and prioritizes its SSH cycle status", () => {
    const node = {
      id: "RFC-HK-1", provider: "rfchost", country_code: "HK", power: "running", network: "unknown",
      window: { end: "2026-12-22T00:00:00+08:00", source: "vnstat_month_rotate" },
      health: { primary: { known: true, up: true } }
    };
    const makeSnapshot = (collection_status: string) => normalizeRouteStatus({
      ...input, nodes: [{ ...node, collection_status }],
      domains: [{ ...input.domains[1], published_nodes: [node.id] }]
    });
    expect(makeSnapshot("online").nodes[0]).toMatchObject({
      id: node.id, provider: "RFCHOST", condition: "up", resetEstimated: false
    });
    const offline = makeSnapshot("offline");
    expect(offline.nodes[0].condition).toBe("collection_offline");
    expect(offline.domains[0].nodeIds).toEqual([node.id]);
  });

  it("reports throttling independently of probe success and omits origin addresses", () => {
    const { nodes, domains } = normalizeRouteStatus(input);
    expect(nodes[0]).toMatchObject({
      id: "hk-1", countryCode: "HK", condition: "throttled", remainingGb: 0,
      resetAt: "2026-12-12T04:14:35+08:00", resetEstimated: true
    });
    expect(nodes[0]).not.toHaveProperty("attention");
    expect(nodes[1]).toMatchObject({
      countryCode: null, condition: "up", usedGb: null, meteringStale: true, resetPending: true, resetAt: null
    });
    expect(domains).toEqual([
      { name: "ai.example.test", routing: "proxied", nodeIds: [], withdrawn: [], originCountryCode: "SG", originPublished: true, ttlSeconds: 300, stale: false },
      { name: "another.example.test", routing: "direct", nodeIds: ["hk-2"], withdrawn: [], originCountryCode: null, originPublished: false, ttlSeconds: 60, stale: true, status: "readFailed" }
    ]);
    expect(JSON.stringify(domains)).not.toContain("192.0.2.20");
  });

  it("shows only confirmed controller withdrawals, scoped to the domain and its published set", () => {
    const { domains } = normalizeRouteStatus({
      ...input,
      domains: [
        { ...input.domains[0], published_nodes: [], paused: {
          "hk-1": "health_failure", "hk-2": "budget_imbalance", unrecognized: "ssh_unreachable"
        } },
        { ...input.domains[1], condition: undefined, paused: { "hk-1": "budget_protection", "hk-2": "health_failure" } },
        { name: "next.example.test", condition: "dns_reconciliation_pending",
          published_nodes: [], paused: { "hk-2": "ssh_unreachable" } },
        { name: "limited.example.test", published_nodes: [],
          paused: { "hk-1": "provider_throttled" }, planned_change_reason: "health_failure" },
        { name: "ssh.example.test", published_nodes: [], paused: { "hk-2": "ssh_unreachable" } }
      ]
    });
    expect(domains.map((domain) => domain.withdrawn)).toEqual([
      [{ nodeId: "hk-1", status: "unavailable" }, { nodeId: "hk-2", status: "partially_unavailable" }],
      [{ nodeId: "hk-1", status: "partially_unavailable" }],
      [],
      [],
      [{ nodeId: "hk-2", status: "unavailable" }]
    ]);
  });

  it("distinguishes automatic DNS propagation from conflicts", () => {
    const { domains } = normalizeRouteStatus({
      ...input,
      domains: ["dns_reconciliation_pending", "additions_verified", "manual_dns_drift",
        "unmanaged_record_conflict", "dns_read_failed"].map((condition, index) => ({
        ...input.domains[1], name: `dns-${index}.example.test`, condition
      }))
    });
    expect(domains.map((domain) => domain.status))
      .toEqual(["syncing", "syncing", "conflict", "conflict", "readFailed"]);
    expect(domains.every((domain) => domain.stale)).toBe(true);
  });

  it("keeps node status and published records independent of domain probes", () => {
    const { nodes, domains } = normalizeRouteStatus({
      ...input,
      nodes: [
        { id: "hk-1", power: "running", network: "normal", health: {
          first: { known: true, up: false }, second: { known: true, up: true }
        } },
        { id: "hk-2", power: "stopped", health: { first: { known: true, up: true } } },
        { id: "hk-3", power: "unknown", health: { first: { known: true, up: true } } }
      ],
      domains: [{
        name: "edge.example.test", published_nodes: ["hk-1"], records: [
          { proxied: false, effective_ttl: 60 }, { proxied: true, effective_ttl: 300 }
        ]
      }]
    });
    expect(nodes[0]).toMatchObject({ condition: "up", quotaGb: null, usedGb: null });
    expect(nodes[1].condition).toBe("down");
    expect(nodes[2].condition).toBe("unknown");
    expect(domains[0]).toMatchObject({ routing: "mixed", nodeIds: ["hk-1"], ttlSeconds: null });
  });

  it("rejects a bad snapshot and leaves the banner optional", () => {
    expect(() => normalizeRouteStatus({ generated_at: updatedAt, nodes: [], domains: null })).toThrow();
    expect(getRouteStatusEndpoint(" ")).toBeNull();
    expect(() => getRouteStatusEndpoint("file:///tmp/status.json")).toThrow();
    expect(() => getRouteStatusEndpoint("https://user:password@example.test/v1/status")).toThrow();
  });

  it("limits the displayed DNS domains without changing the controller snapshot or its nodes", () => {
    const snapshot = normalizeRouteStatus(input);
    const visible = filterRouteStatusDomains(snapshot, " AI.EXAMPLE.TEST., ai.example.test unknown.example.test ");
    expect(visible?.domains).toEqual([snapshot.domains[0]]);
    expect(visible?.nodes).toEqual(snapshot.nodes);
    expect(snapshot.domains).toHaveLength(2);
    expect(filterRouteStatusDomains(snapshot, "another.example.test AI.EXAMPLE.TEST")?.domains).toEqual(snapshot.domains);
  });

  it("shows all domains when the allowlist is blank and hides the DNS list when none match", () => {
    const snapshot = normalizeRouteStatus(input);
    expect(filterRouteStatusDomains(snapshot, undefined)).toBe(snapshot);
    expect(filterRouteStatusDomains(snapshot, " , ")).toBe(snapshot);
    expect(filterRouteStatusDomains(snapshot, "unknown.example.test")).toEqual({ ...snapshot, domains: [] });
    expect(filterRouteStatusDomains(null, "ai.example.test")).toBeNull();
  });

  it("coalesces concurrent reads and retains the last snapshot after a failure", async () => {
    let time = Date.parse(updatedAt);
    const fetcher = vi.fn<typeof fetch>();
    fetcher.mockResolvedValueOnce(Response.json(input)).mockRejectedValueOnce(new Error("offline"));
    const getStatus = createRouteStatusCache(new URL("https://example.test/v1/status"), fetcher, () => time);
    const [first, second] = await Promise.all([getStatus(), getStatus()]);
    expect(first).toEqual(second);
    expect(first.stale).toBe(false);
    await getStatus();
    expect(fetcher).toHaveBeenCalledTimes(1);
    time += 60_000;
    expect(await getStatus()).toMatchObject({ stale: true, snapshot: first.snapshot });
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("marks a successful but old controller snapshot stale", async () => {
    const fetcher = vi.fn<typeof fetch>().mockResolvedValue(Response.json(input));
    const getStatus = createRouteStatusCache(
      new URL("https://example.test/v1/status"), fetcher, () => Date.parse(updatedAt) + 120_001
    );
    expect(await getStatus()).toMatchObject({ stale: true });
  });
});
