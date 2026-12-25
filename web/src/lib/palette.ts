import type { State } from "@/live/state";

// Colours for canvases (charts, topology) and inline styles. The same
// values as tailwind.config.js (UI-DESIGN-SYSTEM 3.1): keep both in step.
export const INK = { page: "#151515", raised: "#1F1F1F", line: "#333333", grid: "#2A2A2A", dim: "#6E6E6E", strong: "#F2F2F2", text: "#DEDEDE", soft: "#C8C8C8", quiet: "#9C9C9C", faint: "#8C8C8C" } as const;

// Only what is wrong has a colour; normal is the colour of plain text.
export const STATE: Record<State, string> = {
  normal: INK.soft,
  degraded: "#E8A93A",
  critical: "#F2554A",
  stale: "#A794E0",
  unknown: INK.faint,
  unconfigured: INK.quiet,
};

// The topology, as in V1: a device and a line that work are green.
export const TOPO: Record<State, string> = { ...STATE, normal: "#4ADE80", degraded: "#FBBF24", critical: "#F87171" };

export const ACCENT = "#6FA8DC";
// Traffic, one pair on every page.
export const DOWN = ACCENT;
export const UP = "#B9AFA0";
// Up to five lines in one chart (the seats of a team, compared targets).
export const SERIES = [ACCENT, "#D58DB2", "#8FB996", "#C9A26B", INK.text] as const;
