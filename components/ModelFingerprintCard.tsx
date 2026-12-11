import { Fingerprint } from "lucide-react";

import { formatDateTime } from "@/lib/format";
import type { AppLocale, TFunction, TranslationKey } from "@/lib/i18n";
import type {
  PanelFingerprintModel,
  PanelFingerprintRun,
  PanelFingerprintSnapshot
} from "@/lib/types";
import styles from "./ModelFingerprintCard.module.css";

interface DisplayProps {
  locale: AppLocale;
  timeZone: string;
  t: TFunction;
}

const effortLabels = new Map(["Low", "Medium", "High", "XHigh", "Max", "Ultra"].map((level) => [level.toLowerCase(), level]));

function displayEffort(value: string | null) {
  return value ? effortLabels.get(value.toLowerCase()) ?? value : null;
}

function observation(run: PanelFingerprintRun | null): TranslationKey {
  if (!run) return "fingerprint.pending";
  switch (run.outcomeCode) {
    case 200:
      if (run.expectedModelsCovered === false) return "fingerprint.uncovered";
      if (run.analysisDecision !== "scored" || run.samplesUsed !== 3 || !run.candidateModel || !run.expectedModels.length) {
        return "fingerprint.scored";
      }
      if (run.expectedModels.includes(run.candidateModel)) return "fingerprint.consistent";
      return run.expectedModelsCovered === true ? "fingerprint.different" : "fingerprint.scored";
    case 230: return "fingerprint.uncertain";
    case 250: return "fingerprint.unavailable";
    case 260: return "fingerprint.interrupted";
    case 270: return run.reasonCode === 1017 ? "fingerprint.noUsage" : "fingerprint.skipped";
    default: return "fingerprint.unknown";
  }
}

function ModelRow({ model, locale, timeZone, t }: DisplayProps & { model: PanelFingerprintModel }) {
  const { lastScoredRun: scored, lastAttempt: attempt } = model;
  const label = observation(scored ?? attempt);
  const effort = displayEffort(model.effort);
  const scoredAt = scored?.finishedAt ?? scored?.startedAt;
  const attemptAt = attempt?.finishedAt ?? attempt?.startedAt;
  const showAttempt = attempt && (!scored || scored.startedAt !== attempt.startedAt);
  function timestamp(value: string) {
    return <time dateTime={value}>{formatDateTime(value, locale, t("common.unknown"), timeZone)}</time>;
  }

  return (
    <li className={styles.row}>
      <div className={styles.head}>
        <span className={styles.model} title={model.requestedModel}>
          <strong>{model.displayName}</strong>
          {effort ? <> <span className={styles.effort}>{effort}</span></> : null}
        </span>
        <span className={styles.verdict} data-status={label.replace("fingerprint.", "")}>{t(label)}</span>
      </div>
      {scored ? (
        <p className={styles.detail}>
          {scored.candidateModel ? <span>{t("fingerprint.candidate")} {scored.candidateDisplayName ?? scored.candidateModel}</span> : null}
          {scored.probability != null ? (
            <span>{t("fingerprint.probability")} {new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 }).format(scored.probability)}</span>
          ) : null}
          {scoredAt ? <span>{t("fingerprint.lastScored")} {timestamp(scoredAt)}</span> : null}
        </p>
      ) : null}
      {showAttempt && attemptAt ? (
        <p className={styles.detail}>
          <span>{t("fingerprint.lastAttempt")} {timestamp(attemptAt)}</span>
          {scored ? <span>{t(observation(attempt))}</span> : null}
        </p>
      ) : null}
    </li>
  );
}

export function ModelFingerprintCard({ data, locale, timeZone, t }: DisplayProps & { data: PanelFingerprintSnapshot }) {
  return (
    <section className={styles.card} aria-label={t("fingerprint.title")}>
      <h3 className={styles.title}><Fingerprint size={16} aria-hidden />{t("fingerprint.title")}</h3>
      {data.sourceState === "stale" ? (
        <p className={styles.detail}><span className={styles.stale}>{t("fingerprint.stale")}</span>
          {data.generatedAt ? <time dateTime={data.generatedAt}>{formatDateTime(data.generatedAt, locale, t("common.unknown"), timeZone)}</time> : null}
        </p>
      ) : null}
      {data.models.length > 0 ? (
        <ul className={styles.rows}>
          {data.models.map((model) => (
            <ModelRow key={model.requestedModel} model={model} locale={locale} timeZone={timeZone} t={t} />
          ))}
        </ul>
      ) : (
        <p className={styles.detail}>{t(data.sourceState === "unavailable" ? "fingerprint.sourceUnavailable" : "fingerprint.noTargets")}</p>
      )}
    </section>
  );
}
