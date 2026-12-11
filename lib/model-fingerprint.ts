import type { PanelFingerprintModel, PanelFingerprintRun, PanelFingerprintSnapshot } from "@/lib/types";

const CACHE_MS = 30_000;
const MAX_AGE_MS = 15 * 60_000;
const MAX_BYTES = 2 * 1024 * 1024;

interface Config {
  endpoint: string;
  instanceId: string;
  names: Map<string, string>;
}

function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("Invalid monitor record");
  return value as Record<string, unknown>;
}

function label(value: unknown): string | null {
  return typeof value === "string" && value.trim().length > 0 && value.length <= 256 && !/[\x00-\x1f\x7f]/.test(value)
    ? value.trim() : null;
}

function iso(value: unknown): string | null {
  if (typeof value !== "string" || !/^\d{4}-\d\d-\d\dT/.test(value)) return null;
  const timestamp = Date.parse(value);
  return Number.isFinite(timestamp) ? new Date(timestamp).toISOString() : null;
}

function strings(value: unknown): string[] {
  return Array.isArray(value) ? value.map(label).filter((item): item is string => item !== null) : [];
}

function configFromEnv(env: Readonly<Record<string, string | undefined>>): Config {
  const url = new URL(env.MODEL_MONITOR_BASE_URL!.trim());
  if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || url.search || url.hash) {
    throw new Error("Invalid model monitor URL");
  }
  const names = new Map<string, string>();
  const aliases = env.MODEL_MONITOR_MODEL_NAMES?.trim();
  if (aliases) {
    for (const [id, name] of Object.entries(record(JSON.parse(aliases)))) {
      const display = label(name);
      if (display && label(id)) names.set(id, display);
    }
  }
  return {
    endpoint: url.href.replace(/\/+$/, "") + "/public/v1/accounts",
    instanceId: env.MODEL_MONITOR_INSTANCE_ID?.trim() || "",
    names
  };
}

function run(value: unknown, id: number, model: string, names: Map<string, string>): PanelFingerprintRun | null {
  if (value == null) return null;
  const obj = record(value);
  const startedAt = iso(obj.startedAt);
  if (obj.accountId !== id || obj.requestedModel !== model || !startedAt ||
      typeof obj.outcomeCode !== "number" || !Number.isSafeInteger(obj.outcomeCode)) {
    throw new Error("Invalid model monitor run");
  }
  const candidateModel = label(obj.candidateModel);
  return {
    outcomeCode: obj.outcomeCode,
    reasonCode: typeof obj.reasonCode === "number" && Number.isSafeInteger(obj.reasonCode) ? obj.reasonCode : null,
    expectedModels: strings(obj.expectedModels),
    expectedModelsCovered: typeof obj.expectedModelsCovered === "boolean" ? obj.expectedModelsCovered : null,
    candidateModel,
    candidateDisplayName: candidateModel && (names.get(candidateModel) ?? candidateModel),
    candidateFamily: label(obj.candidateFamily),
    probability: typeof obj.probability === "number" && obj.probability >= 0 && obj.probability <= 1 ? obj.probability : null,
    analysisDecision: label(obj.analysisDecision),
    samplesUsed: Number.isInteger(obj.samplesUsed) && Number(obj.samplesUsed) >= 0 && Number(obj.samplesUsed) <= 3 ? Number(obj.samplesUsed) : 0,
    startedAt,
    finishedAt: iso(obj.finishedAt)
  };
}

function modelRow(value: unknown, id: number, names: Map<string, string>): PanelFingerprintModel {
  const obj = record(value);
  const model = label(obj.requestedModel);
  if (obj.accountId !== id || !model) throw new Error("Invalid model monitor target");
  return {
    requestedModel: model,
    displayName: names.get(model) ?? model,
    effort: label(obj.requestedEffort)?.toLowerCase() ?? null,
    expectedModels: strings(obj.expectedModels),
    lastAttempt: run(obj.lastAttempt, id, model, names),
    lastScoredRun: run(obj.lastScoredRun, id, model, names),
    nextScheduledAt: iso(obj.nextScheduledAt)
  };
}

interface Snapshot {
  timestamp: number;
  generatedAt: string;
  accounts: Map<number, PanelFingerprintModel[]>;
}

function normalize(value: unknown, config: Config, visibleIds: number[], now: number): Snapshot {
  const obj = record(value);
  if ((config.instanceId && obj.instanceId !== config.instanceId) || !Array.isArray(obj.accounts)) {
    throw new Error("Invalid model monitor envelope");
  }
  const generatedAt = iso(obj.generatedAt);
  if (!generatedAt) throw new Error("Missing monitor snapshot time");
  const timestamp = Date.parse(generatedAt);
  if (timestamp > now + 60_000 || now - timestamp > MAX_AGE_MS) throw new Error("Expired monitor snapshot");
  const accounts = new Map<number, PanelFingerprintModel[]>();
  const allowed = new Set(visibleIds);
  for (const raw of obj.accounts) {
    const account = record(raw);
    const id = account.accountId;
    if (typeof id !== "number" || !allowed.has(id)) continue;
    if (!Array.isArray(account.models) || accounts.has(id)) throw new Error("Invalid model monitor account");
    accounts.set(id, account.models.map((item) => modelRow(item, id, config.names)));
  }
  return { timestamp, generatedAt, accounts };
}

async function boundedJson(response: Response): Promise<unknown> {
  if (!response.ok || !response.body) throw new Error("Monitor unavailable");
  if (Number(response.headers.get("content-length")) > MAX_BYTES) {
    await response.body.cancel();
    throw new Error("Monitor response too large");
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  const parts: string[] = [];
  let size = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > MAX_BYTES) {
        await reader.cancel();
        throw new Error("Monitor response too large");
      }
      parts.push(decoder.decode(value, { stream: true }));
    }
    parts.push(decoder.decode());
  } finally {
    reader.releaseLock();
  }
  return JSON.parse(parts.join(""));
}

interface Cache {
  key: string;
  refreshAfter: number;
  failed: boolean;
  snapshot?: Snapshot;
  pending?: Promise<void>;
}

export type AccountFingerprints = Map<number, PanelFingerprintSnapshot>;

export function createFingerprintReader(fetcher: typeof fetch = fetch, clock = Date.now) {
  let cache: Cache | undefined;
  return async function read(ids: number[], env: Readonly<Record<string, string | undefined>> = process.env): Promise<AccountFingerprints> {
    if (!env.MODEL_MONITOR_BASE_URL?.trim()) return new Map();
    const key = JSON.stringify([env.MODEL_MONITOR_BASE_URL, env.MODEL_MONITOR_INSTANCE_ID, env.MODEL_MONITOR_MODEL_NAMES, ids]);
    if (!cache || cache.key !== key) cache = { key, refreshAfter: 0, failed: false };
    const entry = cache;
    if (clock() >= entry.refreshAfter && !entry.pending) {
      entry.pending = (async () => {
        try {
          const config = configFromEnv(env);
          const response = await fetcher(config.endpoint, {
            signal: AbortSignal.timeout(2000), cache: "no-store", redirect: "error",
            headers: { Accept: "application/json" }
          });
          entry.snapshot = normalize(await boundedJson(response), config, ids, clock());
          entry.failed = false;
        } catch {
          entry.failed = true;
        } finally {
          entry.refreshAfter = clock() + CACHE_MS;
        }
      })().finally(() => { entry.pending = undefined; });
    }
    await entry.pending;
    const result: AccountFingerprints = new Map();
    const snapshot = entry.snapshot;
    if (!snapshot || clock() - snapshot.timestamp > MAX_AGE_MS) {
      for (const id of ids) result.set(id, { sourceState: "unavailable", generatedAt: null, models: [] });
      return result;
    }
    const sourceState = entry.failed || clock() - snapshot.timestamp > CACHE_MS * 2 ? "stale" : "fresh";
    for (const id of ids) {
      result.set(id, { sourceState, generatedAt: snapshot.generatedAt, models: snapshot.accounts.get(id) ?? [] });
    }
    return result;
  };
}

export const readAccountFingerprints = createFingerprintReader();
