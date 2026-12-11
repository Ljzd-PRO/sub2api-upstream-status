import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ModelFingerprintCard } from "@/components/ModelFingerprintCard";
import { translate } from "@/lib/i18n";
import type { AppLocale } from "@/lib/i18n";
import type { PanelFingerprintModel, PanelFingerprintRun, PanelFingerprintSnapshot } from "@/lib/types";

const scored: PanelFingerprintRun = {
  outcomeCode: 200, reasonCode: null, candidateModel: "model-a", candidateDisplayName: "Model A",
  candidateFamily: null, probability: 0.87, analysisDecision: "scored", samplesUsed: 3,
  expectedModels: ["model-a"], expectedModelsCovered: true, startedAt: "2026-12-11T14:00:00Z", finishedAt: "2026-12-11T14:02:00Z"
};
const model: PanelFingerprintModel = {
  requestedModel: "gpt-6.2-sol", displayName: "GPT-6.2 Sol", expectedModels: ["model-a"],
  effort: "xhigh", lastScoredRun: scored, lastAttempt: scored, nextScheduledAt: null
};
function render(models: PanelFingerprintModel[], sourceState: PanelFingerprintSnapshot["sourceState"] = "fresh", locale: AppLocale = "zh-CN") {
  return renderToStaticMarkup(
    <ModelFingerprintCard
      data={{ models, sourceState, generatedAt: "2026-12-11T22:00:00Z" }}
      locale={locale} timeZone="Asia/Shanghai" t={(key) => translate(locale, key)}
    />
  );
}

describe("ModelFingerprintCard", () => {
  it("renders independent model rows and the six effort labels across locales", () => {
    const efforts = ["low", "medium", "high", "xhigh", "max", "ultra"];
    const html = render(efforts.map((effort, index) => ({ ...model, requestedModel: `model-${index}`, effort })), "fresh", "zh-TW");
    expect(html.match(/<li\b/g)).toHaveLength(6);
    for (const label of ["Low", "Medium", "High", "XHigh", "Max", "Ultra"]) expect(html).toContain(`>${label}<`);
    expect(html).toContain("GPT-6.2 Sol");
    expect(html).toContain("模型指紋檢測");
    expect(html).toContain("與預期一致");
    expect(html).toContain("87%");
    expect(html).not.toContain("最近檢測");
  });

  it("keeps the scored identity visible after a skipped attempt", () => {
    const skipped: PanelFingerprintRun = {
      ...scored, outcomeCode: 270, reasonCode: 1017, candidateModel: null, candidateDisplayName: null,
      analysisDecision: null, probability: null, samplesUsed: 0,
      startedAt: "2026-12-11T18:00:00Z", finishedAt: "2026-12-11T18:00:02Z"
    };
    const html = render([{ ...model, lastAttempt: skipped }], "stale");
    for (const label of ["最接近模型 Model A", "与预期一致", "最近检测", "无新增用量，已跳过", "结果已过期", "12月12日"]) {
      expect(html).toContain(label);
    }
    expect(html).toContain('dateTime="2026-12-11T14:02:00Z"');
    expect(html).toContain('dateTime="2026-12-11T18:00:02Z"');
  });

  it("renders data availability and exact model comparisons without an invented verdict", () => {
    expect(render([], "unavailable", "en")).toContain("Results unavailable");
    expect(render([{ ...model, lastAttempt: null, lastScoredRun: null }])).toContain("待首次检测");
    const other: PanelFingerprintRun = { ...scored, candidateModel: "model-b", candidateDisplayName: "Model B" };
    expect(render([{ ...model, lastAttempt: other, lastScoredRun: other }])).toContain("候选模型与预期不同");
    const outside = { ...other, expectedModelsCovered: false };
    expect(render([{ ...model, lastAttempt: outside, lastScoredRun: outside }])).toContain("参考库未覆盖");
    const historical = { ...other, expectedModelsCovered: null };
    expect(render([{ ...model, lastAttempt: historical, lastScoredRun: historical }])).not.toContain("候选模型与预期不同");
    const noBaseline = { ...other, expectedModels: [] };
    expect(render([{ ...model, lastAttempt: noBaseline, lastScoredRun: noBaseline }])).not.toContain("候选模型与预期不同");
    expect(render([{ ...model, effort: null }])).not.toContain("XHigh");
  });
});
