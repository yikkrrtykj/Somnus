import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { ACCENT, STATE } from "@/lib/palette";
import { smoke, type HistorySeries, type Smoke } from "@/live/history";
import { Chart, type ChartSeries } from "./Chart";

// PingChart is the latency of one target: the median line, the single
// answers behind it, and the loss. Every latency chart of the console is this one; the event screen
// keeps its own.
export function PingChart({ hist, window, height, compact, yFloor, testId, service, moment }: { hist?: HistorySeries; window?: [number, number]; height: number; compact?: boolean; yFloor?: number; testId?: string; service?: boolean; moment?: [number, number] }) {
  const { t } = useTranslation();
  const from = window?.[0];
  const to = window?.[1];
  const s = useMemo(() => smoke(hist, from !== undefined && to !== undefined ? [from, to] : undefined), [hist, from, to]);
  return (
    <Chart
      testId={testId}
      t={s.t}
      range={window}
      unit="ms"
      compact={compact}
      yAxis={compact && height > 40}
      height={height}
      yFloor={yFloor}
      moment={moment}
      series={[
        { label: t("proto.ping.median"), color: ACCENT, values: s.mid, smoke: smokeOf(s), dots: s.step ? undefined : s.own },
        { label: t(service ? "proto.ping.failed" : "proto.ping.loss"), color: STATE.critical, values: lossOf(s), told: s.loss, bars: true },
      ]}
    />
  );
}

export const smokeOf = (s: Smoke): ChartSeries["smoke"] => (s.step ? s : undefined);
export const lossOf = (s: Smoke) => s.loss.map((x) => (x !== null && x > 0 ? x : null));
