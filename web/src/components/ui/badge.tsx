import { cn } from "@/lib/utils";
import type { ReactNode } from "react";

const tones = {
  normal: "border-bg-3 text-state-normal",
  degraded: "border-state-degraded/50 text-state-degraded",
  critical: "border-state-critical/50 text-state-critical",
  stale: "border-state-stale/50 text-state-stale",
  unknown: "border-bg-3 text-slate-300",
  unconfigured: "border-state-unconfigured/40 text-state-unconfigured",
} as const;
export type Tone = keyof typeof tones;

export function Badge({ tone = "unknown", children, testId }: { tone?: Tone; children: ReactNode; testId?: string }) {
  return (
    <span data-testid={testId} className={cn("inline-flex items-center gap-1 rounded-sm border px-1.5 py-0.5 text-xs", tones[tone])}>
      {children}
    </span>
  );
}
