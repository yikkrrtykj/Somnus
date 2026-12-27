import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type { AlertCategory } from "./alerts";

// The timeline of a period, and the fault and day reports. The server puts
// them together and writes the words; the page shows them.

export type AtKind = "probed" | "received" | "found" | "set";

export interface TimelineEntry {
  at: string;
  until?: string;
  at_kind: AtKind;
  // It may have happened up to so many seconds before at.
  precision_s: number;
  kind: string;
  source: string;
  subject: string;
  device_id?: string;
  port_id?: string;
  port?: string;
  seat?: boolean; // a cable put in or pulled at a player's port
  category?: AlertCategory;
  line?: boolean; // of an Internet line
  from?: string;
  to?: string;
  text?: string;
  ref?: string;
  // The first alert of the fault it belongs to.
  fault?: string;
}

export interface RecordGap {
  from: string;
  to: string;
  reason: "monitor_stopped" | "prometheus_stopped";
  precision_s: number;
}

export interface FaultGroup {
  id: string;
  subject: string;
  category: AlertCategory;
  line?: boolean;
  since: string;
  until?: string;
  alerts: string[];
  outage: boolean;
  seconds: number;
}

export interface TimelineData {
  start: string;
  end: string;
  entries: TimelineEntry[];
  total: number;
  gaps: RecordGap[];
  gaps_known: boolean;
  faults: FaultGroup[];
  missing: string[];
}

export interface FaultNote {
  cause: string;
  action: string;
  remark: string;
  by: string;
  at: string;
  rev: number;
}

export interface SavedReport {
  id: string;
  kind: "fault" | "daily";
  ref: string;
  rev: number;
  subject: string;
  created_by: string;
  created_at: string;
}

export interface ReportTable {
  title?: string;
  head?: string[]; // without it every other cell names the one after it
  rows: string[][];
}

export interface ReportSection {
  title: string;
  lines: string[];
  tables?: ReportTable[];
  plots?: { chart: string; title: string; names: string[] | null }[];
}

// A report saved by 2.2.8 has a title and sections of lines only.
export interface ReportText {
  title: string;
  info?: ReportTable;
  sections: ReportSection[];
}

export interface ReportSpan {
  a: number;
  b: number;
  kind: "down" | "gap";
}

// What a report draws, without words; places on the time axis are 0 to 1.
export interface ReportChart {
  id: string;
  kind: "lines" | "strips";
  from: string;
  to: string;
  ticks: { at: number; label: string }[];
  offset_s: number;
  unit?: string;
  step_s?: number;
  top?: number;
  marks?: number[];
  values?: (number | null)[][];
  down?: ReportSpan[];
  strips?: (ReportSpan[] | null)[];
}

export interface ReportView extends SavedReport {
  report: { fault?: FaultGroup; alerts?: { address?: string }[]; start?: string; end?: string };
  charts?: ReportChart[];
  text: Record<string, ReportText>;
  notes?: FaultNote[];
}

// What a page asks for: a fault by an alert's id, a day, or a saved report.
export type ReportRef = { fault: string } | { day: string } | { report: string };

const iso = (s: number) => new Date(s * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");
const base = (ws?: string) => `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}`;
const period = ([from, to]: [number, number]) => `start=${iso(from)}&end=${iso(to)}`;

export function useTimeline(ws: string | undefined, [from, to]: [number, number]) {
  return useQuery<TimelineData>({
    queryKey: ["timeline", ws, to - from, from, to],
    enabled: !!ws && to > from,
    retry: false,
    placeholderData: (old, prev) => (prev?.queryKey[1] === ws && prev?.queryKey[2] === to - from ? old : undefined),
    queryFn: ({ signal }) => api<TimelineData>("GET", `${base(ws)}/timeline?${period([from, to])}`, undefined, signal),
  });
}

export const packageHref = (ws: string | undefined, window: [number, number]) => `${base(ws)}/timeline/package?${period(window)}`;

export function useReport(ws: string | undefined, ref: ReportRef | null) {
  const path = !ref ? "" : "fault" in ref ? `/faults/${encodeURIComponent(ref.fault)}/report` : "day" in ref ? `/day-reports/${encodeURIComponent(ref.day)}` : `/reports/${encodeURIComponent(ref.report)}`;
  return useQuery<ReportView>({
    queryKey: ["report", ws, path],
    enabled: !!ws && !!path,
    retry: false,
    // A saved report never changes.
    refetchInterval: ref && "report" in ref ? false : 30_000,
    queryFn: ({ signal }) => api<ReportView>("GET", `${base(ws)}${path}`, undefined, signal),
  });
}

export function useReports(ws: string | undefined) {
  return useQuery({
    queryKey: ["reports", ws],
    enabled: !!ws,
    refetchInterval: 60_000,
    queryFn: async ({ signal }) => (await api<{ reports: SavedReport[] | null }>("GET", `${base(ws)}/reports`, undefined, signal)).reports ?? [],
  });
}

export function useReportActions(ws: string | undefined) {
  const qc = useQueryClient();
  const again = (...keys: string[]) => () => {
    for (const k of keys) void qc.invalidateQueries({ queryKey: [k, ws] });
  };
  return {
    note: useMutation({ mutationFn: (n: { id: string } & Pick<FaultNote, "cause" | "action" | "remark">) => api<FaultNote>("PUT", `${base(ws)}/faults/${encodeURIComponent(n.id)}/note`, { cause: n.cause, action: n.action, remark: n.remark }), onSuccess: again("report") }),
    save: useMutation({ mutationFn: (r: Pick<SavedReport, "kind" | "ref">) => api<SavedReport>("POST", `${base(ws)}/reports`, { kind: r.kind, ref: r.ref }), onSuccess: again("reports") }),
  };
}

export const wordHref = (ws: string | undefined, id: string, lang: string) => `${base(ws)}/reports/${encodeURIComponent(id)}/word?lang=${encodeURIComponent(lang)}`;

// plain is a report as text, to be pasted somewhere.
export function plain(r: ReportText): string {
  const sheet = (t: ReportTable) => [t.title, ...[...(t.head ? [t.head] : []), ...t.rows].map((c) => c.join("\t"))].filter((x): x is string => x !== undefined);
  const out = [r.title, ...(r.info ? sheet(r.info) : [])];
  for (const s of r.sections) out.push("", s.title, ...s.lines, ...(s.tables ?? []).flatMap(sheet));
  return out.join("\n");
}
