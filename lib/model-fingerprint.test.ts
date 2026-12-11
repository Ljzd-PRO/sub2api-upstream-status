import { describe, expect, it, vi } from "vitest";
import { createFingerprintReader } from "./model-fingerprint";

const epoch = Date.parse("2026-12-12T00:00:00Z");
const env = { MODEL_MONITOR_BASE_URL: "http://monitor:8090", MODEL_MONITOR_INSTANCE_ID: "sg1",
  MODEL_MONITOR_MODEL_NAMES: JSON.stringify({ "test-model": "Friendly model" }) };

function envelope() {
  const date = new Date(epoch).toISOString();
  const lastRun = { accountId: 9, requestedModel: "test-model", outcomeCode: 200, candidateModel: "test-model",
    expectedModels: ["test-model"], expectedModelsCovered: true, probability: 0.83, samplesUsed: 3, analysisDecision: "scored",
    startedAt: date, finishedAt: date, secret: "private-thing" };
  const model = { accountId: 9, requestedModel: "test-model", requestedEffort: "High",
    expectedModels: ["test-model"], lastScoredRun: lastRun, lastAttempt: { ...lastRun, outcomeCode: 270, reasonCode: 1017 },
    nextScheduledAt: date, hidden: "private-thing" };
  return { generatedAt: date, instanceId: "sg1", accounts: [
    {accountId: 9, models: [model]}, {accountId: 12, models: []}, {accountId: 13, models: [{hidden:"private-thing"}]}
  ] };
}

describe("readAccountFingerprints", () => {
  it("combines simultaneous reads, fetches once and projects just public fields for configured accounts", async () => {
    const fetcher = vi.fn(async () => Response.json(envelope()));
    const read = createFingerprintReader(fetcher, () => epoch);
    const ids = [9, 12, 14];
    const [a, b] = await Promise.all([read(ids,env), read(ids,env)]);
    expect(fetcher).toHaveBeenCalledOnce();
    expect(fetcher).toHaveBeenCalledWith("http://monitor:8090/public/v1/accounts", expect.objectContaining({
      redirect:"error", headers:{Accept:"application/json"}, cache:"no-store"
    }));
    expect(a.get(9)).toEqual(b.get(9));
    expect([...a.keys()]).toEqual([9,12,14]);
    expect(a.get(9)?.models[0]).toMatchObject({displayName:"Friendly model",effort:"high",
      lastAttempt:{outcomeCode:270,reasonCode:1017}, lastScoredRun:{outcomeCode:200,expectedModelsCovered:true,candidateDisplayName:"Friendly model",probability:0.83}});
    expect(a.get(14)).toMatchObject({sourceState:"fresh",models:[]});
    expect(a.get(12)).toMatchObject({sourceState:"fresh",models:[]});
    expect(JSON.stringify([...a])).not.toContain("private-thing");
  });

  it("reports unavailability, limits stale fallback and drops cached accounts once they are unpublished", async () => {
    let now = epoch;
    const fetcher = vi.fn(async () => Response.json(envelope()));
    const read = createFingerprintReader(fetcher, () => now);
    const ids = [9,14];
    await read(ids,env);
    now += 31_000;
    fetcher.mockRejectedValueOnce(new Error("contains sensitive upstream diagnostics"));
    const stale = await read(ids,env);
    expect(stale.get(9)?.sourceState).toBe("stale");
    expect(stale.get(14)).toMatchObject({sourceState:"stale",models:[]});
    expect((await read(ids,env)).get(9)?.sourceState).toBe("stale");
    expect(fetcher).toHaveBeenCalledTimes(2);
    now += 15*60_000;
    fetcher.mockRejectedValueOnce(new Error("network"));
    expect((await read(ids,env)).get(9)).toEqual({sourceState:"unavailable",generatedAt:null,models:[]});
    now += 31_000;
    fetcher.mockResolvedValueOnce(Response.json({...envelope(),generatedAt:new Date(now).toISOString(),accounts:[]}));
    expect((await read(ids,env)).get(9)).toMatchObject({sourceState:"fresh",models:[]});
  });

  it("omits disabled integrations and rejects mismatched instance, account identity and oversize payloads", async () => {
    const fetcher=vi.fn(async()=>Response.json(envelope()));
    const read=createFingerprintReader(fetcher,()=>epoch);
    expect((await read([9],{})).size).toBe(0);
    expect(fetcher).not.toHaveBeenCalled();
    expect((await read([9],{...env, MODEL_MONITOR_INSTANCE_ID:"wrong"})).get(9)?.sourceState).toBe("unavailable");
    const wrong = envelope();
    Object.assign(wrong.accounts[0].models[0],{accountId:123});
    fetcher.mockResolvedValueOnce(Response.json(wrong));
    expect((await read([9],env)).get(9)?.sourceState).toBe("unavailable");
    fetcher.mockResolvedValueOnce(new Response("x".repeat(2*1024*1024+1)));
    expect((await read([9,12],env)).get(9)?.sourceState).toBe("unavailable");
  });
});
