import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { roleFor, useSession } from "@/lib/session";
import { Button } from "@/components/ui/button";
import { ErrorText } from "@/components/ErrorText";
import { cn } from "@/lib/utils";
import { LAYOUTS, teamName, withTeamSize } from "@/live/layouts";
import { checkTeamName, mergeTeamNames, parseTeamNames, type ImportRow } from "@/live/teamNames";
import { TimeProvider } from "../time";
import { TournamentScreen, layoutById, rowsFor } from "./Bigscreen";

// The event's stage is decided on site (Owner 2026-12) and set by an
// operator in 管理 → 本场布局 — never on the event view, which referees
// watch. RC.4 F1: three independent settings.
//   - Layout (teams, seats per team): changes the seat runtime, so it is a
//     configuration draft (diff → pre-flight → apply).
//   - Team positions on the stage (stage_groups / players.team_order) and
//   - players per team on layouts that offer more than one (Issue #224:
//     3 or 4 players on the tournament layouts; bigscreen.team_size /
//     players.team_size) and
//   - team display names (bigscreen.team_names) are display metadata
//     (RC.4 H): saved through the server's display path, which runs the
//     same transaction (revision, pre-flight, apply, audit) at once.
// A name never moves a team and a move never renames one.

interface WorkspaceDetail {
  workspace?: { name: string; lifecycle_generation: number };
  stage_layout?: string;
  stage_groups?: number[][];
  team_size?: number;
}

export function useEventLayout(ws?: string) {
  const q = useQuery({
    queryKey: ["workspace-detail", ws],
    enabled: !!ws,
    queryFn: ({ signal }) => api<WorkspaceDetail>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}`, undefined, signal),
  });
  const id = q.data?.stage_layout;
  return { configured: id && LAYOUTS.some((l) => l.id === id) ? id : null, groups: q.data?.stage_groups ?? null, teamSize: q.data?.team_size ?? 0, loading: q.isLoading };
}

interface Active {
  revision: { revision: number };
  config: Record<string, unknown> & { bigscreen?: Record<string, unknown> & { team_names?: Record<string, string> }; monitor?: Record<string, unknown> & { players?: Record<string, unknown> } };
}

interface DisplayResult {
  level: string;
  changes: number;
  operation: { id: string; to_revision: number; state: string; error_reason?: string } | null;
  repeated: boolean;
}

type DisplayChange = { team_names?: Record<string, string>; stage_groups?: number[][]; team_size?: number };

const FINAL = new Set(["applied", "recovered", "failed", "recovery_failed"]);

function newKey(): string {
  return `display-${crypto.randomUUID()}`;
}

// The display path: the server builds the candidate from the active
// revision with only these fields and refuses anything that is not
// display-only.
function useDisplayApply(ws: string) {
  const qc = useQueryClient();
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/config`;
  return useMutation({
    // Done means applied: the operation is followed until the runtime has
    // confirmed it (a position change waits for the players' next view).
    mutationFn: async (change: DisplayChange) => {
      const active = await api<Active>("GET", base);
      const r = await api<DisplayResult>("POST", `${base}/display`, { expected_revision: active.revision.revision, request_key: newKey(), ...change });
      let op = r.operation;
      for (let i = 0; op && !FINAL.has(op.state) && i < 60; i++) {
        await new Promise((ok) => setTimeout(ok, 500));
        op = await api<NonNullable<DisplayResult["operation"]>>("GET", `${base}/operations/${encodeURIComponent(op.id)}`);
      }
      if (op && op.state !== "applied" && op.state !== "recovered" && FINAL.has(op.state)) throw new Error(op.error_reason || op.state);
      return { ...r, operation: op };
    },
    // Stay pending until the editor has the applied state again, so an
    // edit made meanwhile is not overwritten by the refetch.
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: ["config-active", ws] }),
        qc.invalidateQueries({ queryKey: ["workspace-detail", ws] }),
        qc.invalidateQueries({ queryKey: ["stage", ws] }),
      ]),
  });
}


const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

export function StageSetup({ ws, onDirty }: { ws: string; onDirty?: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const { configured, groups, teamSize: configuredSize, loading } = useEventLayout(ws);
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/config`;
  const active = useQuery({ queryKey: ["config-active", ws], queryFn: ({ signal }) => api<Active>("GET", base, undefined, signal) });
  const savedNames = useMemo(() => active.data?.config.bigscreen?.team_names ?? {}, [active.data]);
  const [picked, setPicked] = useState<string | null>(null);
  const layout = layoutById(picked ?? configured);
  const layoutChanged = configured === null || layout.id !== configured;
  // The starting point: the applied order for the event layout, the
  // physical order for any other layout.
  const initial = rowsFor(layout, layout.id === configured ? groups : null);
  const [rows, setRows] = useState<number[][]>(initial);
  const initialKey = JSON.stringify(initial);
  useEffect(() => setRows(JSON.parse(initialKey) as number[][]), [initialKey]);
  const orderDirty = !same(rows, initial);
  // Players per team: the applied size on the event layout, else the
  // layout's default, until one is picked.
  const [pickedSize, setPickedSize] = useState<number | null>(null);
  const savedSize = configured ? withTeamSize(layoutById(configured), configuredSize).teamSize : 0;
  const size = withTeamSize(layout, pickedSize ?? (layout.id === configured ? configuredSize : 0)).teamSize;
  // Stored as 0 (the layout's default) or the size the layout offers.
  const sizeValue = size === layout.teamSize ? 0 : size;
  const sizeDirty = !layoutChanged && size !== savedSize;
  // Team names being edited (the layout's teams; others are kept as saved).
  const [names, setNames] = useState<Record<string, string>>({});
  const savedKey = JSON.stringify(savedNames);
  useEffect(() => setNames(JSON.parse(savedKey) as Record<string, string>), [savedKey]);
  const teams = layout.groups.flat().sort((a, b) => a - b);
  const edited = useMemo(() => {
    const out: Record<string, string> = { ...savedNames };
    for (const n of teams) {
      const v = (names[String(n)] ?? "").trim();
      if (v) out[String(n)] = v;
      else delete out[String(n)];
    }
    return out;
  }, [names, savedNames, teams]);
  const namesDirty = !same(sortKeys(edited), sortKeys(savedNames));
  const dirty = layoutChanged ? configured !== null || orderDirty : orderDirty || namesDirty || sizeDirty;
  useEffect(() => onDirty?.(dirty), [dirty, onDirty]);
  useEffect(() => () => onDirty?.(false), [onDirty]);
  const name = (id: string) => t(`proto.layouts.${id}` as "proto.layouts.match-5v5");
  const display = useDisplayApply(ws);
  const [done, setDone] = useState<string | null>(null);

  // Choosing a team for a slot swaps it with the slot that held it, so the
  // order stays a permutation of the layout's teams.
  const place = (ri: number, i: number, team: number) => {
    setRows((prev) => {
      const next = prev.map((r) => [...r]);
      const from = next.flatMap((r, rj) => r.map((x, j) => [rj, j, x] as const)).find(([, , x]) => x === team);
      const cur = next[ri]?.[i];
      if (!from || cur === undefined) return prev;
      const [rj, j] = from;
      (next[rj] as number[])[j] = cur;
      (next[ri] as number[])[i] = team;
      return next;
    });
  };

  // A layout change is a runtime change: configuration draft.
  const save = useMutation({
    mutationFn: async () => {
      const act = await api<Active>("GET", base);
      const body = structuredClone(act.config);
      const bs: Record<string, unknown> = { ...(body.bigscreen ?? {}), layout: layout.id, stage_groups: rows, team_size: sizeValue };
      if (!sizeValue) delete bs.team_size;
      body.bigscreen = bs;
      // Keep the seat runtime on the same stage (pre-flight refuses otherwise).
      if (body.monitor?.players) {
        const pl: Record<string, unknown> = { ...body.monitor.players, layout: layout.id, team_order: rows.flat(), team_size: sizeValue };
        if (!sizeValue) delete pl.team_size;
        body.monitor = { ...body.monitor, players: pl };
      }
      return api<{ id: string }>("POST", `${base}/drafts`, { expected_version: 0, base_revision: act.revision.revision, body });
    },
    onSuccess: (d) => {
      onDirty?.(false);
      window.location.hash = `#/admin?tab=config&draft=${encodeURIComponent(d.id)}`;
    },
  });
  const applyDisplay = (change: DisplayChange, what: string) => {
    setDone(null);
    display.mutate(change, { onSuccess: (r) =>
        setDone(
          !r.operation
            ? t("proto.stage.noChange")
            : FINAL.has(r.operation.state)
              ? t("proto.stage.applied2", { what, rev: r.operation.to_revision })
              : t("proto.stage.confirming", { what, rev: r.operation.to_revision }),
        ),
    });
  };
  const nameIssues = teams.map((n) => [n, names[String(n)]?.trim() ? checkTeamName(names[String(n)]?.trim() ?? "") : null] as const).filter(([, e]) => e);

  if (loading) return null;
  return (
    <div className="grid grid-cols-1 gap-2 xl:grid-cols-[minmax(0,34rem)_minmax(0,1fr)]" data-testid="stage-setup">
      <div className="grid content-start gap-2">
        <EventName ws={ws} />
        <section className="rounded-md border border-bg-3 bg-bg-1 p-2 text-xs" data-testid="team-order-editor" data-layout={layout.id}>
          <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[13px] font-semibold text-slate-100">{t("proto.stage.title")}</h2>
            <span className="text-slate-400" data-testid="stage-applied">
              {configured ? t("proto.stage.applied", { name: name(configured) }) : t("proto.stage.notApplied")}
            </span>
          </div>
          <div className="mb-2 flex flex-wrap items-center gap-1" role="radiogroup" aria-label={t("proto.stage.layout")}>
            <span className="w-14 shrink-0 text-slate-500">{t("proto.stage.layout")}</span>
            {LAYOUTS.map((l) => (
              <button
                key={l.id}
                type="button"
                role="radio"
                aria-checked={layout.id === l.id}
                className={cn("inline-flex h-7 items-center gap-1 rounded border px-2", layout.id === l.id ? "border-sky-500/60 bg-bg-3 text-slate-100" : "border-bg-3 text-slate-400 hover:bg-bg-2")}
                onClick={() => setPicked(l.id)}
                data-testid={`stage-layout-${l.id}`}
                data-configured={l.id === configured ? "true" : "false"}
              >
                {l.id === configured ? <span className="h-1.5 w-1.5 rounded-full bg-sky-400" aria-hidden /> : null}
                {name(l.id)}
              </button>
            ))}
          </div>
          {layout.teamSizes.length > 1 ? (
            <div className="mb-2 flex flex-wrap items-center gap-1" role="radiogroup" aria-label={t("proto.stage.teamSize")} data-testid="stage-team-size">
              <span className="w-14 shrink-0 text-slate-500">{t("proto.stage.teamSize")}</span>
              {layout.teamSizes.map((n) => (
                <button
                  key={n}
                  type="button"
                  role="radio"
                  aria-checked={size === n}
                  className={cn("inline-flex h-7 items-center gap-1 rounded border px-2", size === n ? "border-sky-500/60 bg-bg-3 text-slate-100" : "border-bg-3 text-slate-400 hover:bg-bg-2")}
                  onClick={() => setPickedSize(n)}
                  data-testid={`stage-team-size-${n}`}
                  data-configured={!layoutChanged && n === savedSize ? "true" : "false"}
                >
                  {!layoutChanged && n === savedSize ? <span className="h-1.5 w-1.5 rounded-full bg-sky-400" aria-hidden /> : null}
                  {t("proto.stage.players", { n })}
                </button>
              ))}
            </div>
          ) : null}
          <div className="grid gap-1">
            {rows.map((row, ri) => (
              <div key={ri} className="flex flex-wrap items-center gap-1" data-testid={`order-row-${ri}`}>
                <span className="w-14 shrink-0 text-slate-500">{t("proto.stage.row", { n: ri + 1 })}</span>
                {row.map((team, i) => (
                  <select
                    key={i}
                    className="h-7 max-w-[9rem] rounded border border-bg-3 bg-bg-0 px-1 tabular-nums text-slate-200"
                    value={team}
                    onChange={(e) => place(ri, i, Number(e.target.value))}
                    aria-label={t("proto.stage.slot", { row: ri + 1, slot: i + 1 })}
                    data-testid={`order-slot-${ri}-${i}`}
                  >
                    {teams.map((n) => (
                      <option key={n} value={n}>
                        {savedNames[String(n)] ? `${String(n).padStart(2, "0")} ${savedNames[String(n)]}` : String(n).padStart(2, "0")}
                      </option>
                    ))}
                  </select>
                ))}
              </div>
            ))}
          </div>
          <div className="mt-2 flex flex-wrap items-center gap-2">
            {layoutChanged ? (
              <Button size="sm" disabled={save.isPending} onClick={() => save.mutate()} data-testid="order-save" aria-busy={save.isPending}>
                {t("proto.stage.save")}
              </Button>
            ) : (
              <Button
                size="sm"
                disabled={!(orderDirty || sizeDirty) || display.isPending}
                onClick={() =>
                  applyDisplay(
                    { ...(orderDirty ? { stage_groups: rows } : {}), ...(sizeDirty ? { team_size: sizeValue } : {}) },
                    orderDirty && sizeDirty ? t("proto.stage.positionsAndSize") : sizeDirty ? t("proto.stage.teamSize") : t("proto.stage.positions"),
                  )
                }
                data-testid="order-apply"
                aria-busy={display.isPending}
              >
                {sizeDirty && !orderDirty ? t("proto.stage.applySize") : t("proto.stage.applyOrder")}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => setRows(layout.groups.map((r) => [...r]))} data-testid="order-reset">
              {t("proto.stage.reset")}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={!(layoutChanged && configured !== null) && !orderDirty && !sizeDirty}
              onClick={() => {
                setPicked(null);
                setPickedSize(null);
                setRows(rowsFor(layoutById(configured), groups));
              }}
              data-testid="order-discard"
            >
              {t("proto.stage.discard")}
            </Button>
            <ErrorText error={save.error} />
          </div>
          {layoutChanged && configured !== null ? (
            <p className="mt-1 text-slate-400" data-testid="layout-change-note">
              {t("proto.stage.layoutNote")}
            </p>
          ) : null}
        </section>
        <TeamNames
          teams={teams}
          names={names}
          setNames={setNames}
          saved={savedNames}
          disabled={layoutChanged && configured !== null}
          issues={nameIssues.length}
          dirty={namesDirty}
          busy={display.isPending}
          onSave={() => applyDisplay({ team_names: edited }, t("proto.stage.names.title"))}
          onClearAll={() => {
            if (window.confirm(t("proto.stage.names.clearConfirm"))) applyDisplay({ team_names: {} }, t("proto.stage.names.title"));
          }}
        />
        {done ? (
          <p className="rounded border border-state-normal/50 px-2 py-1 text-xs text-state-normal" data-testid="display-applied">
            {done}
          </p>
        ) : null}
        <ErrorText error={display.error} />
      </div>
      {/* What the referees' screen will show once this is applied. */}
      <section className="flex min-h-0 flex-col rounded-md border border-bg-3" data-testid="stage-preview">
        {/* The screen's own 16:9 proportions, so the preview is what the
            referees' screen shows (stacked on a phone). */}
        <div className="min-h-0 sm:aspect-[16/9] sm:overflow-hidden">
          <TimeProvider locked>
            <TournamentScreen preview={{ layoutId: layout.id, groups: rows, teamNames: edited, teamSize: size }} />
          </TimeProvider>
        </div>
      </section>
    </div>
  );
}

function sortKeys(m: Record<string, string>): [string, string][] {
  return Object.entries(m).sort(([a], [b]) => Number(a) - Number(b));
}

// RC.4 F4/F5: one row per team number of the layout, plus a bulk import
// (pasted "number,name" lines, Excel columns or a UTF-8 CSV file) with a
// per-line preview; an import with any error writes nothing.
function TeamNames({
  teams,
  names,
  setNames,
  saved,
  disabled,
  issues,
  dirty,
  busy,
  onSave,
  onClearAll,
}: {
  teams: number[];
  names: Record<string, string>;
  setNames: (f: (prev: Record<string, string>) => Record<string, string>) => void;
  saved: Record<string, string>;
  disabled: boolean;
  issues: number;
  dirty: boolean;
  busy: boolean;
  onSave: () => void;
  onClearAll: () => void;
}) {
  const { t } = useTranslation();
  const [text, setText] = useState("");
  const [preview, setPreview] = useState<ImportRow[] | null>(null);
  const file = useRef<HTMLInputElement>(null);
  const errors = preview?.filter((r) => r.error).length ?? 0;
  const parse = (s: string) => setPreview(parseTeamNames(s, teams));
  return (
    <section className="rounded-md border border-bg-3 bg-bg-1 p-2 text-xs" data-testid="team-names" aria-disabled={disabled}>
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <h2 className="text-[13px] font-semibold text-slate-100">{t("proto.stage.names.title")}</h2>
        <span className="text-slate-500">{t("proto.stage.names.count", { n: teams.filter((n) => saved[String(n)]).length, total: teams.length })}</span>
      </div>
      <div className="grid grid-cols-1 gap-x-3 gap-y-1 sm:grid-cols-2">
        {teams.map((n) => {
          const v = names[String(n)] ?? "";
          const issue = v.trim() ? checkTeamName(v.trim()) : null;
          return (
            <label key={n} className="grid grid-cols-[1.75rem_minmax(0,1fr)] items-center gap-1">
              <span className="text-right tabular-nums text-slate-400">{String(n).padStart(2, "0")}</span>
              <input
                className={cn("h-7 min-w-0 rounded border bg-bg-0 px-1.5 text-slate-100", issue ? "border-state-critical" : "border-bg-3")}
                value={v}
                maxLength={64}
                placeholder={teamName(n)}
                disabled={disabled}
                onChange={(e) => setNames((p) => ({ ...p, [String(n)]: e.target.value }))}
                aria-invalid={!!issue}
                title={issue ? t(`proto.stage.names.err.${issue}`) : undefined}
                data-testid={`team-name-${n}`}
              />
            </label>
          );
        })}
      </div>
      <div className="mt-2 grid gap-1">
        <textarea
          className="h-16 rounded border border-bg-3 bg-bg-0 p-1.5 font-mono text-[12px] text-slate-200"
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setPreview(null);
          }}
          placeholder={t("proto.stage.names.pastePlaceholder")}
          disabled={disabled}
          data-testid="team-names-paste"
          aria-label={t("proto.stage.names.paste")}
        />
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" disabled={disabled || !text.trim()} onClick={() => parse(text)} data-testid="team-names-parse">
            {t("proto.stage.names.check")}
          </Button>
          <input
            ref={file}
            type="file"
            accept=".csv,text/csv,text/plain"
            className="hidden"
            data-testid="team-names-file"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (!f) return;
              if (f.size > 64 * 1024) {
                setPreview([{ line: 0, team: null, name: f.name, error: "format" }]);
                return;
              }
              void f.text().then((s) => {
                setText(s);
                parse(s);
              });
              e.target.value = "";
            }}
          />
          <Button size="sm" variant="outline" disabled={disabled} onClick={() => file.current?.click()} data-testid="team-names-csv">
            {t("proto.stage.names.csv")}
          </Button>
        </div>
        {preview ? (
          <div className="rounded border border-bg-3" data-testid="team-names-preview" data-errors={errors} data-rows={preview.length}>
            <table className="w-full tabular-nums">
              <tbody>
                {preview.map((r) => (
                  <tr key={`${r.line}-${r.team}`} className={r.error ? "text-state-critical" : "text-slate-300"} data-testid={`team-names-row-${r.line}`} data-error={r.error ?? ""}>
                    <td className="w-12 px-1.5 text-slate-500">{t("proto.stage.names.line", { n: r.line })}</td>
                    <td className="w-20 px-1.5">{r.team !== null ? teamName(r.team) : "—"}</td>
                    <td className="max-w-0 truncate px-1.5">{r.name}</td>
                    <td className="px-1.5 text-right">{r.error ? t(`proto.stage.names.err.${r.error}`) : "✓"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <div className="flex items-center justify-between gap-2 border-t border-bg-3 px-1.5 py-1">
              <span className={errors ? "text-state-critical" : "text-slate-400"}>{errors ? t("proto.stage.names.hasErrors", { n: errors }) : t("proto.stage.names.ready", { n: preview.length })}</span>
              <Button
                size="sm"
                disabled={errors > 0 || preview.length === 0}
                onClick={() => {
                  setNames((p) => {
                    const merged = mergeTeamNames(p, preview);
                    return merged;
                  });
                  setPreview(null);
                  setText("");
                }}
                data-testid="team-names-fill"
              >
                {t("proto.stage.names.fill")}
              </Button>
            </div>
          </div>
        ) : null}
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-2">
        <Button size="sm" disabled={disabled || !dirty || issues > 0 || busy} onClick={onSave} data-testid="team-names-save" aria-busy={busy}>
          {t("proto.stage.names.save")}
        </Button>
        <Button size="sm" variant="ghost" disabled={disabled || busy || Object.keys(saved).length === 0} onClick={onClearAll} data-testid="team-names-clear">
          {t("proto.stage.names.clearAll")}
        </Button>
      </div>
    </section>
  );
}

// RC.4 G1: the event name is the Workspace name (one source): the console,
// the Workspace selector, the event screen, fullscreen, Kiosk and the
// browser title all show it. Renaming keeps the Workspace id, its history
// and bindings; it is an administrator's action (workspace.manage).
export function EventName({ ws }: { ws: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const session = useSession();
  const admin = roleFor(session.data, ws) === "admin";
  const detail = useQuery({
    queryKey: ["workspace-detail", ws],
    queryFn: ({ signal }) => api<WorkspaceDetail>("GET", `/api/v2/workspaces/${encodeURIComponent(ws)}`, undefined, signal),
  });
  const current = detail.data?.workspace?.name ?? "";
  const [name, setName] = useState(current);
  useEffect(() => setName(current), [current]);
  const trimmed = name.trim();
  const rename = useMutation({
    mutationFn: () =>
      api("PATCH", `/api/v2/workspaces/${encodeURIComponent(ws)}`, { expected_generation: detail.data?.workspace?.lifecycle_generation ?? 0, name: trimmed }),
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: ["workspace-detail", ws] }),
        qc.invalidateQueries({ queryKey: ["workspaces"] }),
        qc.invalidateQueries({ queryKey: ["stage", ws] }),
      ]),
  });
  if (!detail.data?.workspace) return null;
  return (
    <section className="rounded-md border border-bg-3 bg-bg-1 p-2 text-xs" data-testid="event-name-editor">
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (admin && trimmed && trimmed !== current) rename.mutate();
        }}
      >
        <label className="w-14 shrink-0 text-slate-500" htmlFor="event-name-input">
          {t("proto.stage.eventName")}
        </label>
        <input
          id="event-name-input"
          className="h-7 min-w-0 flex-1 rounded border border-bg-3 bg-bg-0 px-2 text-[13px] text-slate-100 disabled:opacity-70"
          value={name}
          maxLength={128}
          disabled={!admin || rename.isPending}
          onChange={(e) => setName(e.target.value)}
          data-testid="event-name-input"
        />
        {admin ? (
          <Button size="sm" type="submit" disabled={!trimmed || trimmed === current || rename.isPending} aria-busy={rename.isPending} data-testid="event-name-save">
            {t("proto.stage.eventNameSave")}
          </Button>
        ) : (
          <span className="text-slate-500" data-testid="event-name-admin-only">
            {t("proto.stage.eventNameAdmin")}
          </span>
        )}
      </form>
      <ErrorText error={rename.error} />
    </section>
  );
}
