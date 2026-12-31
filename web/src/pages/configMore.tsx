import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, type Tone } from "@/components/ui/badge";
import { ErrorText } from "@/components/ErrorText";
import { ApiError, api, type Workspace } from "@/lib/api";
import { cn } from "@/lib/utils";
import { fmtStampDateTime } from "@/proto/format";
import { changes, type Change, type Words } from "./configModel";
import { Check, Field, Box, ListAt, Row, Rows, Sec, WasAt, button, useForm } from "./form";
import { arr, getAt, isObj, setAt, str, type Obj } from "./json";
import { span } from "./devices";

// The rarely used configuration pages, under "more".

// ---- Seats by hand ---------------------------------------------------------

// For the event whose seats are not found by the port descriptions.
export function SeatsPage() {
  const { t } = useTranslation();
  return (
    <Sec title={t("config.sec.seats")} note={t("config.seatsNote")} testId="cfg-sec-seats">
      <Row>
        <ListAt id="seats" path={["monitor", "players", "static"]} label={t("config.seatsLabel")} w="sm:w-72" lines={10} placeholder={"1-1=10.0.1.11\n1-2=10.0.1.12"} />
        <ListAt id="wired_cidrs" path={["monitor", "players", "wired_cidrs"]} label={t("config.field.wired_cidrs")} w="sm:w-56" placeholder={"10.0.1.0/24"} />
        <ListAt id="wireless_cidrs" path={["monitor", "players", "wireless_cidrs"]} label={t("config.field.wireless_cidrs")} w="sm:w-56" placeholder={"10.0.2.0/24"} />
      </Row>
    </Sec>
  );
}

// ---- When a reading turns yellow -------------------------------------------

// The infrastructure section of an imported configuration has the same two
// numbers: they are kept alike.
export function LimitsPage() {
  const { t } = useTranslation();
  const { body, applied, set } = useForm();
  const change = (key: "loss_pct" | "rtt_ms", v: string) => {
    const n = v === "" ? undefined : Number(v);
    let next = setAt(body, ["monitor", key], n);
    if (isObj(getAt(body, ["infra", "icmp"]))) next = setAt(next, ["infra", "icmp", key], n);
    set(next as Obj);
  };
  return (
    <Sec title={t("config.sec.limits")} note={t("config.limitsNote")} testId="cfg-sec-limits">
      <Row>
        <Field id="loss" label={t("config.field.loss")} w="sm:w-32" half after={<WasAt path={["monitor", "loss_pct"]} undo={() => change("loss_pct", str(getAt(applied, ["monitor", "loss_pct"])))} />}>
          <Box id="loss" range={[1, 100]} value={str(getAt(body, ["monitor", "loss_pct"]))} placeholder={"5"} onChange={(v) => change("loss_pct", v)} />
        </Field>
        <Field id="rtt" label={t("config.field.rtt")} w="sm:w-32" half after={<WasAt path={["monitor", "rtt_ms"]} undo={() => change("rtt_ms", str(getAt(applied, ["monitor", "rtt_ms"])))} />}>
          <Box id="rtt" range={[1, 60000]} value={str(getAt(body, ["monitor", "rtt_ms"]))} placeholder={"50"} onChange={(v) => change("rtt_ms", v)} />
        </Field>
      </Row>
    </Sec>
  );
}

// ---- Speed test ------------------------------------------------------------

const PRIVATE = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"].map((c) => span(c) as [number, number]);
const isPrivate = (a: string) => {
  const n = span(a)?.[0];
  return n !== undefined && PRIVATE.some((r) => n >= r[0] && n <= r[1]);
};

export function SpeedPage() {
  const { t } = useTranslation();
  const { body, applied, set } = useForm();
  const at = ["diagnostics", "iperf"];
  const saved = getAt(body, at);
  const s: Obj = { enabled: false, allow_custom: false, allow_internal: false, servers: [], ...(isObj(saved) ? saved : {}) };
  const rows = arr(s.servers);
  const change = (v: Obj) => set(setAt(body, at, { ...s, ...v }) as Obj);
  return (
    <Sec title={t("config.sec.speed")} testId="cfg-sec-speed">
      <Check id="speed" checked={s.enabled === true} onChange={(v) => change({ enabled: v })}>
        {t("config.field.speedOn")}
      </Check>
      <Rows
        id="speed"
        rows={rows}
        was={arr(getAt(applied, [...at, "servers"]))}
        // A server typed in here may be tested, also one on site.
        onChange={(next) => change({ servers: next.map((r) => ({ label: "", ports: "", ...r, server: str(r.server).trim() })), enabled: s.enabled === true || next.length > rows.length, allow_internal: s.allow_internal === true || next.some((r) => isPrivate(str(r.server).trim())) })}
        columns={[
          { key: "server", label: t("config.field.server"), w: "sm:w-56", placeholder: "iperf.example.com" },
          { key: "label", label: t("config.field.name"), w: "sm:w-40" },
          { key: "ports", label: t("config.field.ports"), w: "sm:w-32", placeholder: "5201-5210" },
        ]}
        add={t("config.addServer")}
        fresh={() => ({ server: "", label: "", ports: "" })}
      />
      <Check id="speed.internal" checked={s.enabled === true && s.allow_internal === true} onChange={(v) => change({ allow_internal: v, enabled: s.enabled === true || v })}>
        {t("config.field.allowInternal")}
      </Check>
    </Sec>
  );
}

// ---- The whole body --------------------------------------------------------

export function JsonPage({ onBad }: { onBad: (bad: boolean) => void }) {
  const { t } = useTranslation();
  const { body, set } = useForm();
  const [text, setText] = useState<string | null>(null);
  const [bad, setBad] = useState(false);
  const mark = (v: boolean) => {
    setBad(v);
    onBad(v);
  };
  return (
    <Sec title={t("config.page.json")} testId="cfg-sec-json">
      <textarea
        className={cn("w-full rounded border bg-bg-0 px-2 py-1 font-mono text-xs text-slate-200", bad ? "border-state-critical" : "border-bg-3")}
        rows={28}
        spellCheck={false}
        aria-label={t("config.page.json")}
        value={text ?? JSON.stringify(body, null, 2)}
        onChange={(e) => {
          setText(e.target.value);
          try {
            const v = JSON.parse(e.target.value) as unknown;
            if (!isObj(v)) throw new Error("not an object");
            mark(false);
            set(v);
          } catch {
            mark(true);
          }
        }}
        onBlur={() => {
          if (!bad) setText(null);
        }}
        data-testid="cfg-json"
      />
      {bad ? <p className="text-xs text-state-critical">{t("config.jsonBad")}</p> : null}
    </Sec>
  );
}

// ---- Revisions -------------------------------------------------------------

export interface Revision {
  revision: number;
  source: string;
  actor: string;
  created_at: string;
}
export interface Step {
  runtime_loaded: string;
  published: string;
  sampled: string;
  verified: boolean;
  error?: string;
}
export interface Operation {
  id: string;
  kind: string;
  state: string;
  from_revision: number;
  to_revision: number;
  steps: Record<string, Step>;
  error_reason?: string;
  created_at: string;
}

export const TERMINAL = new Set(["applied", "failed", "recovered", "recovery_failed"]);
const opTone = (s: string): Tone => (s === "applied" || s === "recovered" ? "normal" : s === "failed" || s === "recovery_failed" ? "critical" : s === "recovering" ? "degraded" : "unknown");
const stepTone = (s: string): Tone => (s === "done" ? "normal" : s === "failed" ? "critical" : s === "not_applicable" ? "unconfigured" : "unknown");

export function useOpError() {
  const { t, i18n } = useTranslation();
  return (code: string) => (i18n.exists(`config.opError.${code}`) ? t(`config.opError.${code}` as "config.opError.runtime_load_failed") : code);
}

export const shortList = (list: Change[], n: number) => list.slice(0, n).map((c) => c.label);

const PAGE_SIZE = 8;

export function HistoryPage({ ws, active, onRestore, busy, w }: { ws: string; active: number; onRestore: (revision: number) => void; busy: boolean; w: Words }) {
  const { t, i18n } = useTranslation();
  const [more, setMore] = useState(false);
  const base = `/api/workspaces/${encodeURIComponent(ws)}/config`;
  const list = useQuery({ queryKey: ["revisions", ws], queryFn: ({ signal }) => api<Revision[]>("GET", `${base}/revisions?limit=20`, undefined, signal) });
  const ops = useQuery({
    queryKey: ["operations", ws],
    queryFn: ({ signal }) => api<Operation[]>("GET", `${base}/operations?limit=10`, undefined, signal),
    refetchInterval: (q) => (q.state.data?.some((o) => !TERMINAL.has(o.state)) ? 1000 : false),
  });
  const shown = (list.data ?? []).slice(0, more ? undefined : PAGE_SIZE);
  // What each one changed: compared with the one before it.
  const bodies = useQueries({
    queries: (list.data ?? []).slice(0, shown.length + 1).map((r) => ({
      queryKey: ["revision", ws, r.revision],
      staleTime: Infinity,
      queryFn: ({ signal }: { signal: AbortSignal }) => api<{ config: Obj }>("GET", `${base}/revisions/${r.revision}`, undefined, signal),
    })),
  });
  const what = (i: number): string => {
    const now = bodies[i]?.data?.config;
    const before = bodies[i + 1]?.data?.config;
    if (!now || !before) return "";
    const found = changes(before, now, {}, w);
    if (!found.length) return t("config.noVisibleChange");
    const names = shortList(found, 4).join(t("config.comma"));
    return found.length > 4 ? t("config.andMore", { list: names, n: found.length }) : names;
  };
  return (
    <>
      <Sec title={t("config.page.history")} testId="cfg-sec-history">
        <ErrorText error={list.error} />
        <ul>
          {shown.map((r, i) => (
            <li key={r.revision} className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-bg-3 py-2 text-sm" data-testid={`cfg-rev-${r.revision}`}>
              <span className="w-20 shrink-0 text-slate-100">{t("config.revisionN", { rev: r.revision })}</span>
              <span className="w-32 shrink-0 tabular-nums text-slate-400">{fmtStampDateTime(r.created_at, i18n.language)}</span>
              <span className="min-w-0 flex-1 text-slate-200 max-sm:order-last max-sm:basis-full">{what(i)}</span>
              {r.revision === active ? (
                <span className="text-slate-400">{t("config.inUse")}</span>
              ) : (
                <button type="button" className={button} disabled={busy} onClick={() => onRestore(r.revision)} data-testid={`cfg-restore-${r.revision}`}>
                  {t("config.goBackTo")}
                </button>
              )}
            </li>
          ))}
        </ul>
        {!more && (list.data?.length ?? 0) > PAGE_SIZE ? (
          <button type="button" className="text-sm text-sky-300 hover:underline" onClick={() => setMore(true)}>
            {t("config.earlier")}
          </button>
        ) : null}
      </Sec>
      <details className="border-t border-bg-3 py-4" data-testid="cfg-operations">
        <summary className="w-fit cursor-pointer text-sm text-slate-300">{t("config.operations")}</summary>
        <ErrorText error={ops.error} />
        <div className="space-y-3 pt-3">
          {(ops.data ?? []).map((o) => (
            <OperationView key={o.id} op={o} />
          ))}
        </div>
      </details>
    </>
  );
}

function OperationView({ op }: { op: Operation }) {
  const { t } = useTranslation();
  const word = useOpError();
  const cell = (v: string) => <Badge tone={stepTone(v)}>{t(`config.stepState.${v}` as "config.stepState.done")}</Badge>;
  return (
    <div className="space-y-1 text-xs" data-testid="operation" data-op-id={op.id} data-state={op.state}>
      <p className="flex flex-wrap items-center gap-2">
        <Badge tone={opTone(op.state)}>{t(`config.opState.${op.state}` as "config.opState.pending")}</Badge>
        <span className="tabular-nums text-slate-300">
          {op.from_revision} → {op.to_revision}
        </span>
        {op.error_reason ? (
          <span className="text-state-critical" data-code={op.error_reason}>
            {word(op.error_reason)}
          </span>
        ) : null}
      </p>
      <div className="overflow-x-auto">
        <table className="text-left">
          <thead className="text-slate-400">
            <tr>
              {(["module", "runtime_loaded", "published", "sampled"] as const).map((k) => (
                <th key={k} className="py-0.5 pr-6 font-normal">
                  {t(`config.stepColumns.${k}`)}
                </th>
              ))}
              <th />
            </tr>
          </thead>
          <tbody>
            {Object.entries(op.steps ?? {}).map(([m, s]) => (
              <tr key={m}>
                <td className="py-0.5 pr-6 text-slate-300">{t(`config.moduleName.${m}` as "config.moduleName.infra", { defaultValue: m })}</td>
                <td className="py-0.5 pr-6">{cell(s.runtime_loaded)}</td>
                <td className="py-0.5 pr-6">{cell(s.published)}</td>
                <td className="py-0.5 pr-6">{cell(s.sampled)}</td>
                <td className="text-state-critical">{s.error ? word(s.error) : null}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// ---- Workspaces ------------------------------------------------------------

async function setLifecycle(ws: string, to: string, name?: string): Promise<void> {
  const at = `/api/workspaces/${encodeURIComponent(ws)}/lifecycle`;
  const { lifecycle } = await api<{ lifecycle: { generation: number } }>("GET", at);
  await api("POST", `${at}/transitions`, { to, expected_generation: lifecycle.generation, confirm_name: name });
}

export function useLifecycle() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ ws, to, name }: { ws: string; to: string; name?: string }) => setLifecycle(ws, to, name),
    onSettled: () => void qc.invalidateQueries({ queryKey: ["workspaces"] }),
  });
}

// The id of a new event: nobody has to think one up. It stays in addresses
// and records and is shown nowhere else than in the list of events.
export function newEventId(used: string[], now: Date): string {
  const day = `event-${now.getFullYear()}${String(now.getMonth() + 1).padStart(2, "0")}${String(now.getDate()).padStart(2, "0")}`;
  let id = day;
  for (let n = 2; used.includes(id); n++) id = `${day}-${n}`;
  return id;
}

// A new event is on from the start: it watches nothing before something is
// filled in and applied.
function NewEvent({ used, onOpen }: { used: string[]; onOpen: (ws: string) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const create = useMutation({
    mutationFn: async () => {
      // The id of a deleted event stays taken and is not in the list.
      const taken = [...used];
      let id = newEventId(taken, new Date());
      for (;;) {
        try {
          await api("POST", "/api/workspaces", { id, name: name.trim() });
          break;
        } catch (e) {
          if (!(e instanceof ApiError && e.status === 409) || taken.length > used.length + 50) throw e;
          taken.push(id);
          id = newEventId(taken, new Date());
        }
      }
      await setLifecycle(id, "active");
      await qc.refetchQueries({ queryKey: ["workspaces"] });
      return id;
    },
    onSuccess: onOpen,
    onError: () => void qc.invalidateQueries({ queryKey: ["workspaces"] }),
  });
  return (
    <form
      className="flex flex-wrap items-center gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        if (name.trim() && !create.isPending) create.mutate();
      }}
    >
      <input className="h-8 w-full rounded border border-bg-3 bg-bg-0 px-2 text-sm text-slate-100 sm:w-72" value={name} maxLength={128} aria-label={t("config.field.eventName")} placeholder={t("config.field.eventName")} onChange={(e) => setName(e.target.value)} data-testid="ws-new-name" />
      <button type="submit" className={button} disabled={!name.trim() || create.isPending} data-testid="ws-new">
        {t("config.newEvent")}
      </button>
      <ErrorText error={create.error} />
    </form>
  );
}

// DeleteEvent asks for the name of the event before it is gone for good.
function DeleteEvent({ event, pending, onDelete, onCancel }: { event: Workspace; pending: boolean; onDelete: () => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const [typed, setTyped] = useState("");
  const right = typed.trim() === event.name.trim();
  return (
    <form
      className="w-full space-y-2 border-l-2 border-state-critical pl-3"
      onSubmit={(e) => {
        e.preventDefault();
        if (right && !pending) onDelete();
      }}
      data-testid={`ws-delete-form-${event.id}`}
    >
      <p className="text-sm text-slate-200">{t("config.deleteWhat", { name: event.name })}</p>
      <div className="flex flex-wrap items-center gap-3">
        <input className="h-8 w-full rounded border border-bg-3 bg-bg-0 px-2 text-sm text-slate-100 sm:w-72" value={typed} autoFocus autoComplete="off" aria-label={t("config.deleteType")} placeholder={t("config.deleteType")} onChange={(e) => setTyped(e.target.value)} data-testid="ws-delete-name" />
        <button type="submit" className={cn(button, "border-state-critical text-state-critical")} disabled={!right || pending} data-testid="ws-delete-confirm">
          {t("config.deleteForever")}
        </button>
        <button type="button" className={button} disabled={pending} onClick={onCancel} data-testid="ws-delete-cancel">
          {t("common.cancel")}
        </button>
      </div>
    </form>
  );
}

export function WorkspacesPage({ canManage, current, onOpen }: { canManage: boolean; current?: string; onOpen?: (ws: string) => void }) {
  const { t } = useTranslation();
  // The event whose Delete was pressed, and why it cannot be deleted.
  const [asked, setAsked] = useState<{ ws: string; why?: "active" | "last" } | null>(null);
  const list = useQuery({ queryKey: ["workspaces"], queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/workspaces", undefined, signal) });
  const move = useLifecycle();
  const events = (list.data ?? []).filter((w) => w.lifecycle !== "template");
  const remove = (w: Workspace) =>
    move.mutate(
      { ws: w.id, to: "deleted", name: w.name },
      {
        onSuccess: () => {
          setAsked(null);
          const next = events.find((x) => x.id !== w.id && x.lifecycle === "active") ?? events.find((x) => x.id !== w.id);
          if (w.id === current && next) onOpen?.(next.id);
        },
      },
    );
  return (
    <Sec title={t("config.page.workspaces")} note={canManage ? undefined : t("config.adminOnly")} testId="control-workspaces">
      <ErrorText error={list.error ?? move.error} />
      <ul>
        {(list.data ?? []).map((w) => (
          <li key={w.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-bg-3 py-2 text-sm" data-testid={`ws-row-${w.id}`}>
            <span className="min-w-0 flex-1 truncate text-slate-100">
              {w.name || w.id} <span className="text-xs text-slate-500">{w.id}</span>
            </span>
            <span className="text-slate-400">{w.lifecycle ? t(`workspaceState.${w.lifecycle}` as "workspaceState.active") : "—"}</span>
            {onOpen ? (
              <button type="button" className={button} onClick={() => onOpen(w.id)} data-testid={`ws-open-${w.id}`}>
                {t("config.openWorkspace")}
              </button>
            ) : null}
            {canManage && (w.lifecycle === "disabled" || w.lifecycle === "active") ? (
              <button type="button" className={button} disabled={move.isPending} onClick={() => {
                setAsked(null);
                move.mutate({ ws: w.id, to: w.lifecycle === "active" ? "disabled" : "active" });
              }} data-testid={`ws-${w.lifecycle === "active" ? "disable" : "enable"}-${w.id}`}>
                {t(w.lifecycle === "active" ? "config.disableWorkspace" : "config.enableWorkspace")}
              </button>
            ) : null}
            {canManage ? (
              <button type="button" className={cn(button, "hover:text-state-critical")} disabled={move.isPending} onClick={() => setAsked(asked?.ws === w.id ? null : { ws: w.id, why: w.lifecycle === "active" ? "active" : events.length < 2 ? "last" : undefined })} data-testid={`ws-delete-${w.id}`}>
                {t("config.deleteEvent")}
              </button>
            ) : null}
            {asked?.ws !== w.id ? null : asked.why ? (
              <p className="w-full text-sm text-state-degraded" data-testid={`ws-delete-why-${w.id}`}>
                {t(asked.why === "active" ? "config.deleteActive" : "config.deleteLast")}
              </p>
            ) : (
              <DeleteEvent event={w} pending={move.isPending} onDelete={() => remove(w)} onCancel={() => setAsked(null)} />
            )}
          </li>
        ))}
      </ul>
      {canManage && onOpen && list.data ? <NewEvent used={list.data.map((w) => w.id)} onOpen={onOpen} /> : null}
    </Sec>
  );
}
