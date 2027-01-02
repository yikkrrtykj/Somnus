import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ask } from "@/components/Ask";
import { ErrorText } from "@/components/ErrorText";
import { api, ApiError, loadJSON, requestKey, storeJSON, type Workspace } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { roleFor, useSession } from "@/lib/session";
import { leaveQuestion } from "@/lib/questions";
import { cn } from "@/lib/utils";
import type { PingView } from "@/live/infra";
import { domainView, useLive } from "@/live/live";
import { fmtStampDateTime } from "@/proto/format";
import { setParam, useHashRoute } from "@/proto/time";
import { EXTRA, MAIN, PARTS, changes, hasSecrets, isTaken, overridden, pageOf, pageOfCheck, problems, secretAgain, stopped, taken, unchanged, withSecrets, type Change, type ConfigPageId, type SecretId, type Secrets, type Watched, type Words } from "./configModel";
import { HistoryPage, JsonPage, LimitsPage, SeatsPage, SpeedPage, TERMINAL, WorkspacesPage, useLifecycle, useOpError, type Operation, type Revision } from "./configMore";
import { EventPage, FeishuPage, SwitchPage, WanPage, WirelessPage } from "./configPages";
import { withSections } from "./devices";
import { FormContext, button, type Discovery, type Form } from "./form";
import { getAt, merge3, same, setAt, str, type Obj } from "./json";

// The configuration of one Workspace: five pages, edited in place, and one
// button that saves and applies. Behind the button the transaction of the
// server is unchanged (draft, pre-flight, apply, revision, automatic
// recovery): an edit is kept here until then, a failed check changes
// nothing, and a pending apply keeps its request key so that a retry is the
// same request (C-R05).

interface Active {
  revision: Revision;
  config: Obj;
}
interface Draft {
  id: string;
  base_revision: number;
  version: number;
  body: Obj;
  updated_at: string;
}
interface Check {
  id: string;
  status: "pass" | "warn" | "fail" | "not_applicable";
  reason?: string;
  params?: Record<string, unknown>;
}
interface Preflight {
  id: string;
  ok: boolean;
  checks: Check[];
}
const eventName = (o: unknown) => str(getAt(o, ["basics", "event_name"])).trim();

interface PendingApply {
  draft_id: string;
  preflight_id: string;
  expected_revision: number;
  request_key: string;
}
// base: the configuration an edit started from.
interface Edit {
  base: Active;
  body: Obj;
}
interface Fault {
  page: ConfigPageId;
  id?: string;
  text: string;
  detail?: string;
}

export function ConfigPage({ ws, onDirty, onOpenWorkspace, reviews }: { ws: string; onDirty?: (dirty: boolean) => void; onOpenWorkspace: (ws: string, draft?: string) => void; reviews?: ReactNode }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const base = `/api/workspaces/${encodeURIComponent(ws)}/config`;
  const pendingKey = `somnus.apply.${ws}`;
  const trackedKey = `somnus.op.${ws}`;
  const admin = roleFor(useSession().data, ws) === "admin";
  // The rules name their texts by key; TypeScript cannot follow that far.
  const w = useCallback<Words>((key, params) => (t as unknown as Words)(key.startsWith("layoutName.") ? `proto.layouts.${key.slice(11)}` : `config.${key}`, { ...params, interpolation: { escapeValue: false } }), [t]);

  const active = useQuery({ queryKey: ["config", ws], queryFn: ({ signal }) => api<Active>("GET", base, undefined, signal), refetchInterval: 30_000 });
  const drafts = useQuery({ queryKey: ["drafts", ws], queryFn: ({ signal }) => api<Draft[]>("GET", `${base}/drafts`, undefined, signal) });
  const discovery = useQuery({ queryKey: ["collection-discovery", ws], queryFn: ({ signal }) => api<Discovery>("GET", `/api/workspaces/${encodeURIComponent(ws)}/collection/discovery`, undefined, signal), refetchInterval: 10_000, retry: false });
  const workspaces = useQuery({ queryKey: ["workspaces"], queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/workspaces", undefined, signal) });
  const live = useLive(ws);

  const [edit, setEdit] = useState<Edit | null>(null);
  const [secrets, setSecrets] = useState<Secrets>({});
  // The draft an edit came from: that one is applied.
  const [from, setFrom] = useState<{ id: string; version: number } | null>(null);
  const [jsonBad, setJsonBad] = useState(false);
  const [tried, setTried] = useState(false);
  const [refused, setRefused] = useState<Fault[]>([]);
  const [asking, setAsking] = useState<Watched[] | null>(null);
  const [showChanges, setShowChanges] = useState(false);
  const [step, setStep] = useState<"" | "check" | "apply">("");
  const [error, setError] = useState<unknown>(null);
  const [merged, setMerged] = useState<{ rev: number; clash: string[] } | null>(null);
  const [pending, setPending] = useState<PendingApply | null>(() => loadJSON<PendingApply>(pendingKey));
  const [trackedId, setTrackedId] = useState<string | null>(() => loadJSON<string>(trackedKey));
  const lifecycle = useLifecycle();

  const applied = active.data?.config;
  const body = edit?.body ?? applied;
  const dirty = !!edit && (!same(edit.body, edit.base.config) || hasSecrets(secrets) || !!from);
  useEffect(() => onDirty?.(dirty || jsonBad), [dirty, jsonBad, onDirty]);
  useEffect(() => () => onDirty?.(false), [onDirty]);
  // Who leaves the page while it is being checked gave the change up.
  const left = useRef(false);
  useEffect(() => {
    left.current = false;
    return () => {
      left.current = true;
    };
  }, []);
  useEffect(() => {
    if (!dirty && !jsonBad) return;
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty, jsonBad]);

  const track = (id: string | null) => {
    setTrackedId(id);
    storeJSON(trackedKey, id);
  };
  const reset = () => {
    setEdit(null);
    setSecrets({});
    setFrom(null);
    setJsonBad(false);
    setTried(false);
    setRefused([]);
    setAsking(null);
    setShowChanges(false);
    setError(null);
    setMerged(null);
  };
  const touched = () => {
    setRefused([]);
    setAsking(null);
    setError(null);
    if (trackedId && tracked.data && TERMINAL.has(tracked.data.state)) track(null);
  };
  const set = (next: Obj) => {
    const now = active.data;
    if (!now) return;
    touched();
    const base = edit?.base ?? now;
    setEdit({ base, body: page !== "json" && unchanged(base.config, next) ? base.config : next });
  };
  const form: Form | null = body
    ? {
        ws,
        body,
        applied: applied ?? {},
        set,
        patch: (path, value) => set(setAt(body, path, value) as Obj),
        secrets,
        setSecret: (id: SecretId, value: string) => {
          const now = active.data;
          if (!now) return;
          touched();
          setEdit((e) => e ?? { base: now, body });
          setSecrets((s) => ({ ...s, [id]: value }));
        },
        bad: new Map(),
        found: discovery.data,
        revision: active.data?.revision.revision ?? 0,
        save: () => void save(),
        saving: !!step,
      }
    : null;

  // A draft that was left opens here as an edit.
  const route = useHashRoute();
  const wanted = route.params.get("draft");
  const mergeOnto = (from0: Obj, mine: Obj, now: Active) => {
    const next = merge3(from0, mine, now.config) as Obj;
    // A stored draft keeps the configuration it was made on: this is a new one.
    setFrom(null);
    setEdit({ base: now, body: next });
    setMerged({ rev: now.revision.revision, clash: overridden(from0, next, now.config, w) });
  };
  const open = async (d: Draft) => {
    const now = active.data;
    if (!now || step) return;
    reset();
    if (d.base_revision === now.revision.revision) {
      setEdit({ base: now, body: d.body });
      setFrom({ id: d.id, version: d.version });
      return;
    }
    // It was made on an earlier configuration: only what it changed there is
    // put on top of the current one, and saved as a new draft.
    setStep("check");
    try {
      const base0 = d.base_revision > 0 ? (await api<Active>("GET", `${base}/revisions/${d.base_revision}`)).config : {};
      mergeOnto(base0, d.body, now);
    } catch (e) {
      setError(e);
    } finally {
      setStep("");
    }
  };
  const opened = useRef<string | null>(null);
  useEffect(() => {
    const d = drafts.data?.find((x) => x.id === wanted);
    if (!d || !active.data || step || opened.current === d.id) return;
    opened.current = d.id;
    void open(d);
    setParam("draft", undefined);
  }); // eslint-disable-line react-hooks/exhaustive-deps

  // The operation started here is found again after the page was reloaded.
  const tracked = useQuery({
    queryKey: ["operation", ws, trackedId],
    enabled: !!trackedId,
    queryFn: ({ signal }) => api<Operation>("GET", `${base}/operations/${trackedId}`, undefined, signal),
    refetchInterval: (q) => (q.state.data && TERMINAL.has(q.state.data.state) ? false : 1000),
  });
  const refresh = () => {
    for (const k of ["config", "drafts", "operations", "revisions", "workspace-detail", "stage", "config-active", "collection-discovery"]) void qc.invalidateQueries({ queryKey: [k, ws] });
  };
  const opState = tracked.data?.state;
  useEffect(() => {
    if (opState) refresh();
  }, [opState]); // eslint-disable-line react-hooks/exhaustive-deps

  // ---- Save and apply ------------------------------------------------------

  const list = useMemo(() => (body ? problems(body, secrets) : []), [body, secrets]);
  const faults: Fault[] = [
    ...(tried ? list.map((p): Fault => ({ page: p.page, id: p.id, text: `${w(`sec.${p.sec}`)}${p.field ? ` ${w(`field.${p.field}`, p.params)}` : ""}${t("config.colon")}${w(`bad.${p.text}`, p.params)}` })) : []),
    ...refused,
  ];
  if (form) form.bad = new Map([...(tried ? list.map((p): [string, string] => [p.id, w(`bad.${p.text}`, p.params)]) : []), ...refused.flatMap((f): [string, string][] => (f.id ? [[f.id, t("config.fillAgain")]] : []))]);
  const pings = domainView<PingView>(live, "ping", serverNow()).body?.targets ?? [];
  const nameOf = (address: string) => pings.find((x) => x.address === address && x.name !== address)?.name ?? "";

  const applying = (p: PendingApply, name = eventName(edit?.body)) => {
    setPending(p);
    storeJSON(pendingKey, p);
    // An older result must not read as the one of this request.
    track(null);
    setStep("apply");
    return api<{ operation: Operation }>("POST", `${base}/apply`, p)
      .then(async (r) => {
        setPending(null);
        storeJSON(pendingKey, null);
        reset();
        track(r.operation.id);
        refresh();
        await rename(name).catch(setError);
      })
      .catch((e: unknown) => {
        // A definite refusal ends the request; without an answer it stays,
        // and the retry is the same request.
        if (e instanceof ApiError && e.status !== 0) {
          setPending(null);
          storeJSON(pendingKey, null);
        }
        setError(e);
      })
      .finally(() => setStep(""));
  };

  // The event has one name: a new one is given to the Workspace too.
  const rename = async (name: string) => {
    if (!admin || !name || name === eventName(applied)) return;
    const d = await api<{ workspace?: { name: string; lifecycle_generation: number } }>("GET", `/api/workspaces/${encodeURIComponent(ws)}`);
    if (d.workspace && d.workspace.name !== name) await api("PATCH", `/api/workspaces/${encodeURIComponent(ws)}`, { expected_generation: d.workspace.lifecycle_generation, name });
    void qc.invalidateQueries({ queryKey: ["workspaces"] });
  };

  // check runs the pre-flight of a draft and applies it when it passes.
  const check = async (d: Draft, revision: number, keep: boolean) => {
    const drop = () => (keep ? Promise.resolve() : api("DELETE", `${base}/drafts/${d.id}`).catch(() => undefined));
    const pf = await api<Preflight>("POST", `${base}/drafts/${d.id}/preflight`).catch(async (e: unknown) => {
      await drop();
      throw e;
    });
    if (left.current) {
      await drop();
      return undefined;
    }
    if (pf.ok) return applying({ draft_id: d.id, preflight_id: pf.id, expected_revision: revision, request_key: requestKey("ui-apply") }, eventName(d.body));
    const failed = pf.checks.filter((c) => c.status === "fail");
    setRefused([
      ...taken(failed).map((x): Fault => ({
        page: "workspaces",
        text: t("config.takenBy", { n: x.addresses.length, event: workspaces.data?.find((e) => e.id === x.ws)?.name || x.ws, list: x.addresses.slice(0, 3).join(t("config.listSep")) + (x.addresses.length > 3 ? t("config.listMore") : ""), interpolation: { escapeValue: false } }),
      })),
      ...failed
        .filter((c) => !isTaken(c.reason))
        .map((c) => ({
          page: pageOfCheck(c.id),
          text: c.reason && i18n.exists(`config.checkReason.${c.reason}`) ? w(`checkReason.${c.reason}`, c.params) : (c.reason ?? c.id),
          detail: str(c.params?.detail),
        })),
    ]);
    await drop();
    return undefined;
  };

  const save = async (confirmed?: boolean) => {
    if (!edit || step) return;
    setTried(true);
    setRefused([]);
    setError(null);
    if (list.length || jsonBad) return;
    const gone = stopped(edit.base.config, edit.body, discovery.data?.switches ?? [], nameOf);
    if (gone.length && !confirmed) {
      setAsking(gone);
      return;
    }
    setAsking(null);
    setStep("check");
    try {
      const now = await api<Active>("GET", base);
      if (now.revision.revision !== edit.base.revision.revision) {
        qc.setQueryData(["config", ws], now);
        return;
      }
      let next = withSecrets(withSections(edit.body), secrets);
      next = setAt(next, ["basics", "event_name"], eventName(next) || (workspaces.data?.find((x) => x.id === ws)?.name ?? "")) as Obj;
      const d = from
        ? await api<Draft>("PUT", `${base}/drafts/${from.id}`, { expected_version: from.version, base_revision: now.revision.revision, body: next })
        : await api<Draft>("POST", `${base}/drafts`, { expected_version: 0, base_revision: now.revision.revision, body: next });
      if (from) setFrom({ id: d.id, version: d.version });
      await check(d, now.revision.revision, !!from);
    } catch (e) {
      const again = e instanceof ApiError && e.reason === "secret_keep_destination_changed" ? secretAgain(edit.body, str(e.params?.path), str(e.params?.field), w) : undefined;
      if (again) setRefused([again]);
      else setError(e);
    } finally {
      setStep("");
    }
  };

  // Going back is an apply of the earlier configuration: it is checked like
  // any other, and what ran until now stays in the list.
  const goBack = async (revision: number) => {
    if (step || !active.data) return;
    if (dirty && !(await ask(leaveQuestion(t)))) return;
    reset();
    setStep("check");
    try {
      const d = await api<Draft>("POST", `${base}/revisions/${revision}/restore`);
      await check(d, active.data.revision.revision, false);
    } catch (e) {
      setError(e);
    } finally {
      setStep("");
    }
  };

  // Somebody else applied another configuration meanwhile.
  const behind = !!edit && !!active.data && active.data.revision.revision !== edit.base.revision.revision && !step;
  const takeOver = () => {
    if (!edit || !active.data) return;
    mergeOnto(edit.base.config, edit.body, active.data);
    setError(null);
  };

  // ---- Page ----------------------------------------------------------------

  const page = pageOf(route.params.get("mod") ?? route.params.get("tab"));
  const extras = EXTRA;
  const [more, setMore] = useState(false);
  const moreOpen = more || (extras as readonly string[]).includes(page);
  const go = async (p: ConfigPageId, id?: string) => {
    if (jsonBad && p !== page && !(await ask({ text: t("config.leaveJson"), yes: t("config.leaveYes"), no: t("config.leaveNo") }))) return;
    if (p !== page) setJsonBad(false);
    setParam("mod", p);
    if (id) window.setTimeout(() => document.getElementById(`f-${id}`)?.scrollIntoView({ block: "center" }), 50);
  };
  const count = (p: ConfigPageId) => faults.filter((f) => f.page === p).length;
  const changed = edit && dirty ? changes(edit.base.config, edit.body, secrets, w) : [];
  const edited = (p: ConfigPageId, sec?: string) => changed.filter((c) => c.page === p && (!sec || c.sec === sec)).length;
  // A long page is gone through by its parts.
  const parts = PARTS[page] ?? [];
  const goPart = (sec: string) => document.querySelector(`[data-testid=cfg-sec-${sec}]`)?.scrollIntoView({ block: "start" });
  const tally = (n: number) => (n ? <span className="ml-auto shrink-0 pl-1 text-xs font-normal tabular-nums text-sky-300">{t("config.editedN", { n })}</span> : null);
  const nav = (p: ConfigPageId, inset?: boolean) => (
    <button
      key={p}
      type="button"
      className={cn("flex w-full items-center rounded px-2 py-1.5 text-left text-sm", inset && "pl-5", p === page ? "bg-bg-2 font-semibold text-slate-100" : "text-slate-300 hover:bg-bg-2/60")}
      aria-current={p === page ? "page" : undefined}
      onClick={() => void go(p)}
      data-testid={`config-mod-${p}`}
    >
      {t(`config.page.${p}`)}
      {count(p) ? <span className="ml-auto text-xs font-semibold text-state-critical">{t("config.faultN", { n: count(p) })}</span> : tally(edited(p))}
    </button>
  );
  const partList = (
    <ul className="mb-1 ml-2 border-l border-bg-3" data-testid="config-parts">
      {parts.map((s) => (
        <li key={s}>
          <button type="button" className="flex w-full items-center py-1 pl-3 pr-2 text-left text-xs text-slate-400 hover:text-slate-100" onClick={() => goPart(s)} data-testid={`config-part-${s}`}>
            {w(`sec.${s}`)}
            {tally(edited(page, s))}
          </button>
        </li>
      ))}
    </ul>
  );
  const theirs = behind && edit && active.data ? changes(edit.base.config, active.data.config, {}, w) : [];
  const state = workspaces.data?.find((x) => x.id === ws)?.lifecycle;
  const waiting = (drafts.data ?? []).filter((d) => d.id !== from?.id && d.id !== pending?.draft_id && !step);
  const op = tracked.data;

  return (
    <div className="flex flex-1 flex-col" data-testid="config-page" data-module={page} data-revision={active.data?.revision.revision} data-dirty={dirty}>
      {reviews}
      <ErrorText error={active.error} />
      {state === "disabled" && !dirty ? (
        <div className="mb-3 flex flex-wrap items-center gap-3 border-t border-state-degraded/60 py-2 text-sm text-state-degraded" data-testid="config-disabled">
          <span>{t("config.notEnabled")}</span>
          {admin ? (
            <button type="button" className={button} disabled={lifecycle.isPending} onClick={() => lifecycle.mutate({ ws, to: "active" })} data-testid="config-enable">
              {t("config.enableWorkspace")}
            </button>
          ) : null}
          <ErrorText error={lifecycle.error} />
        </div>
      ) : null}
      {waiting.map((d) => (
        <div key={d.id} className="mb-3 flex flex-wrap items-center gap-3 border-t border-bg-3 py-2 text-sm text-slate-300" data-testid="config-waiting">
          <span>{t("config.waitingDraft", { time: fmtStampDateTime(d.updated_at, i18n.language) })}</span>
          <button type="button" className={button} onClick={() => void (async () => (!dirty || (await ask(leaveQuestion(t)))) && open(d))()} data-testid="config-waiting-open">
            {t("config.waitingOpen")}
          </button>
          <button
            type="button"
            className={button}
            onClick={() =>
              void ask({ text: t("config.waitingDropSure"), yes: t("config.waitingDrop") }).then((yes) => {
                if (yes) void api("DELETE", `${base}/drafts/${d.id}`).catch(setError).finally(refresh);
              })
            }
            data-testid="config-waiting-drop"
          >
            {t("config.waitingDrop")}
          </button>
        </div>
      ))}
      <div className="grid flex-1 content-start gap-x-6 lg:grid-cols-[10rem_minmax(0,1fr)]">
        <nav aria-label={t("config.pages")} className="lg:sticky lg:top-[3.25rem] lg:self-start" data-testid="config-modules">
          <select className="mb-3 h-9 w-full rounded border border-bg-3 bg-bg-0 px-2 text-sm text-slate-100 lg:hidden" value={page} onChange={(e) => void go(e.target.value as ConfigPageId)} aria-label={t("config.pages")} data-testid="config-module-select">
            {[...MAIN, ...extras].map((p) => (
              <option key={p} value={p}>
                {t(`config.page.${p}`)}
                {count(p) ? ` (${t("config.faultN", { n: count(p) })})` : edited(p) ? ` (${t("config.editedN", { n: edited(p) })})` : ""}
              </option>
            ))}
          </select>
          {parts.length ? (
            <div className="-mt-1 mb-3 flex flex-wrap gap-x-4 gap-y-1 text-sm lg:hidden" data-testid="config-parts-row">
              {parts.map((s) => (
                <button key={s} type="button" className={cn("py-1", edited(page, s) ? "text-sky-300" : "text-slate-400")} onClick={() => goPart(s)}>
                  {w(`sec.${s}`)}
                </button>
              ))}
            </div>
          ) : null}
          <div className="hidden border-t border-bg-3 pt-2 lg:block">
            {MAIN.map((p) => (
              <div key={p}>
                {nav(p)}
                {p === page && parts.length ? partList : null}
              </div>
            ))}
            <button type="button" className="mt-2 block w-full border-t border-bg-3 px-2 pb-1 pt-2 text-left text-sm text-slate-400 hover:text-slate-200" aria-expanded={moreOpen} onClick={() => setMore(!moreOpen)} data-testid="config-more">
              {moreOpen ? "▾ " : "› "}
              {t("config.more")}
            </button>
            {moreOpen ? extras.map((p) => nav(p, true)) : null}
          </div>
        </nav>
        <main className="min-w-0 pb-6" data-testid={`config-module-${page}`}>
          {form ? (
            <FormContext.Provider value={form}>
              {/* What is being saved is what was there when the button was pressed. */}
              <fieldset className="min-w-0" disabled={!!step || !!pending} data-testid="config-form">
                {page === "event" ? <EventPage /> : null}
                {page === "wan" ? <WanPage /> : null}
                {page === "switches" ? <SwitchPage /> : null}
                {page === "wireless" ? <WirelessPage /> : null}
                {page === "feishu" ? <FeishuPage /> : null}
                {page === "seats" ? <SeatsPage /> : null}
                {page === "limits" ? <LimitsPage /> : null}
                {page === "speed" ? <SpeedPage /> : null}
                {page === "json" ? <JsonPage onBad={setJsonBad} /> : null}
                {page === "history" && active.data ? <HistoryPage ws={ws} active={active.data.revision.revision} busy={!!step} onRestore={(r) => void goBack(r)} w={w} /> : null}
              </fieldset>
            </FormContext.Provider>
          ) : null}
          {page === "workspaces" ? <WorkspacesPage canManage={admin} current={ws} onOpen={onOpenWorkspace} /> : null}
        </main>
      </div>

      <div className="sticky bottom-0 z-20 -mx-2 border-t border-bg-3 bg-bg-2 px-4 py-2.5 text-sm" data-testid="config-change-bar">
        <span className="pointer-events-none absolute bottom-full right-1.5 mb-1 select-none text-xs leading-none text-[#6E6E6E]" data-testid="config-byline" aria-hidden>
          {t("common.byline")}
        </span>
        {showChanges && changed.length ? <ChangeList list={changed} /> : null}
        {behind ? (
          <div className="pb-2" data-testid="config-behind">
            <p className="font-semibold text-state-degraded">{t("config.behind", { rev: active.data?.revision.revision })}</p>
            <ChangeList list={theirs} />
          </div>
        ) : null}
        {merged ? (
          <p className="pb-2 text-slate-300" data-testid="config-merged">
            {t("config.merged", { rev: merged.rev })}
            {merged.clash.length ? ` ${t("config.mergedClash", { list: merged.clash.join(", ") })}` : ""}
          </p>
        ) : null}
        {asking ? (
          <div className="pb-2" data-testid="config-stops">
            <p className="font-semibold text-state-degraded">{t("config.stops", { n: asking.length })}</p>
            <p className="text-slate-200">{t("config.stopsList", { list: asking.slice(0, 12).map((x) => (x.name ? t("config.nameAt", { name: x.name, ip: x.address }) : x.address)).join(t("config.comma")) })}</p>
          </div>
        ) : null}
        {refused.filter((f) => f.detail).map((f, i) => (
          <p key={i} className="pb-1 text-xs text-slate-400">
            {f.detail}
          </p>
        ))}
        <ErrorText error={error} />
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <Status step={step} op={op} faults={faults} n={changed.length} dirty={dirty} jsonBad={jsonBad} onDismiss={() => track(null)} />
          {faults.slice(0, 4).map((f, i) => (
            <button key={i} type="button" className="text-left text-sky-300 hover:underline" onClick={() => void go(f.page, f.id)} data-testid={`config-fault-${f.id ?? f.page}`}>
              {f.text}
            </button>
          ))}
          <span className="ml-auto" />
          {pending && !step ? (
            <span className="flex flex-wrap items-center gap-3" data-testid="apply-pending" data-request-key={pending.request_key}>
              <span className="text-state-degraded">{t("config.noAnswer")}</span>
              <button type="button" className={button} onClick={() => void applying(pending)} data-testid="apply-retry">
                {t("config.retry")}
              </button>
            </span>
          ) : null}
          {changed.length && !faults.length ? (
            <button type="button" className="text-sky-300 hover:underline" aria-expanded={showChanges} onClick={() => setShowChanges(!showChanges)} data-testid="config-show-changes">
              {t(showChanges ? "config.hideChanges" : "config.showChanges")}
            </button>
          ) : null}
          {!dirty && !step && op && op.state === "applied" && active.data?.revision.revision === op.to_revision && op.from_revision > 0 ? (
            <button type="button" className="text-sky-300 hover:underline" onClick={() => void goBack(op.from_revision)} data-testid="config-undo">
              {t("config.undo")}
            </button>
          ) : null}
          <span className="ml-auto flex items-center gap-3 sm:ml-0">
            {dirty || jsonBad ? (
              <button
                type="button"
                className={button}
                disabled={!!step}
                onClick={() => {
                  if (asking) setAsking(null);
                  else void ask({ text: t("config.dropSure"), yes: t("config.drop"), no: t("config.leaveNo") }).then((yes) => yes && reset());
                }}
                data-testid="config-drop"
              >
                {t(asking ? "config.keepThem" : "config.drop")}
              </button>
            ) : null}
            {behind ? (
              <button type="button" className={cn(button, "border-sky-500/60 bg-sky-600 text-white hover:bg-sky-500")} onClick={takeOver} data-testid="config-take-over">
                {t("config.goOn")}
              </button>
            ) : (
              <button
                type="button"
                className={cn(button, dirty && "border-sky-500/60 bg-sky-600 text-white hover:bg-sky-500")}
                disabled={!dirty || !!step || !!pending}
                onClick={() => void save(!!asking)}
                data-testid="config-save"
              >
                {asking ? t("config.saveStops", { n: asking.length }) : t("config.save")}
              </button>
            )}
          </span>
        </div>
      </div>
    </div>
  );
}

function ChangeList({ list }: { list: Change[] }) {
  const { t } = useTranslation();
  return (
    <ul className="max-h-60 space-y-1 overflow-y-auto pb-3" data-testid="config-changes">
      {list.map((c) => (
        <li key={c.key} className="flex flex-wrap gap-x-4" data-testid={`change-${c.key}`}>
          <span className="w-32 shrink-0 text-slate-400 max-sm:hidden">{t(`config.page.${c.page}`)}</span>
          <span className="w-52 shrink-0 text-slate-100">{c.label}</span>
          <span className="min-w-0 break-all">
            {c.before ? <span className="text-slate-400">{c.before}</span> : null}
            {c.before && c.after ? <span className="px-2 text-slate-500">→</span> : null}
            {c.after ? <span className="text-slate-100">{c.before ? c.after : t("config.added", { value: c.after })}</span> : <span className="pl-2 text-slate-100">{t("config.removed")}</span>}
          </span>
        </li>
      ))}
    </ul>
  );
}

// Status is the one line on where the configuration stands.
function Status({ step, op, faults, n, dirty, jsonBad, onDismiss }: { step: string; op?: Operation; faults: Fault[]; n: number; dirty: boolean; jsonBad: boolean; onDismiss: () => void }) {
  const { t } = useTranslation();
  const word = useOpError();
  const line = (state: string, tone: string, text: string) => (
    <span className={tone} data-testid="config-status" data-state={state} data-op-id={op?.id}>
      {text}
    </span>
  );
  if (step) return line("busy", "text-slate-200", t(step === "check" ? "config.checking" : "config.applying"));
  if (jsonBad) return line("bad", "font-semibold text-state-critical", t("config.jsonBad"));
  if (faults.length) return line("bad", "font-semibold text-state-critical", t("config.notSaved", { n: faults.length }));
  if (dirty) return line("dirty", "text-slate-200", t("config.changedN", { n: Math.max(1, n) }));
  if (!op) return line("clean", "text-slate-500", t("config.clean"));
  if (op.state === "applied" || op.state === "recovered")
    return (
      <>
        {line(op.state, "text-slate-100", op.state === "applied" ? t("config.done", { rev: op.to_revision }) : t("config.recovered", { rev: op.to_revision }))}
        <button type="button" className="text-slate-400 hover:text-slate-200" onClick={onDismiss}>
          {t("common.close")}
        </button>
      </>
    );
  if (op.state === "failed" || op.state === "recovery_failed")
    return (
      <>
        {line(op.state, "font-semibold text-state-critical", `${t(op.state === "failed" ? "config.failed" : "config.recoveryFailed")}${op.error_reason ? t("config.colon") + word(op.error_reason) : ""}`)}
        <button type="button" className="text-slate-400 hover:text-slate-200" onClick={onDismiss}>
          {t("common.close")}
        </button>
      </>
    );
  // Applied and running; the first samples are still coming in.
  return line(op.state, "text-slate-200", op.state === "pending" ? t("config.waitingSamples", { rev: op.to_revision }) : t("config.applying"));
}
