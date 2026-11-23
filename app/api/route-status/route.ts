import { NextResponse } from "next/server";

import {
  createRouteStatusCache,
  filterRouteStatusDomains,
  getRouteStatusEndpoint,
  routeStatusRefreshIntervalSeconds
} from "@/lib/route-status";
import type { RouteStatusPayload } from "@/lib/types";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

let service: { url: string; getStatus: ReturnType<typeof createRouteStatusCache> } | null = null;

export async function GET() {
  const payload: RouteStatusPayload = {
    enabled: true,
    refreshIntervalSeconds: routeStatusRefreshIntervalSeconds,
    snapshot: null,
    stale: false
  };

  try {
    const endpoint = getRouteStatusEndpoint();
    if (!endpoint) {
      service = null;
      payload.enabled = false;
    } else {
      if (service?.url !== endpoint.href) {
        service = { url: endpoint.href, getStatus: createRouteStatusCache(endpoint) };
      }
      Object.assign(payload, await service.getStatus());
      payload.snapshot = filterRouteStatusDomains(payload.snapshot, process.env.DNS_BUDGET_VISIBLE_DOMAINS);
    }
  } catch {
    service = null;
  }

  return NextResponse.json(payload, { headers: { "Cache-Control": "no-store" } });
}
