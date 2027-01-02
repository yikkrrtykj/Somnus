import { Fragment, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Copy, Flag, Play } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { roleFor, useSession } from "@/lib/session";
import { cn, copyText } from "@/lib/utils";
import { lineSays, routeCopy, routeEnd, routeLength, routeSays, TRACED_GROUPS, useRouteActions, useRoutes, type RouteDiff, type RouteHop, type RouteRun, type RouteRunView, type RouteView } from "@/live/routes";
import { fmtMs, fmtStampDateTime } from "../format";
import { setParam, useHashRoute } from "../time";
import { Panel } from "../ui";

// The route to a game server or another configured target, beside the one of
// a good day: from which router on it is another. Traced on request only.

const btn = "inline-flex h-7 items-center gap-1 rounded border border-bg-3 bg-bg-2 px-2 text-xs text-slate-200 hover:bg-bg-3 disabled:opacity-50";

function Cell({ h, end }: { h: RouteHop | undefined; end: number }) {
  const { t } = useTranslation();
  if (!h || (h.n > end && end > 0)) return null;
  if (!h.answered) return <span className="text-slate-500">{t("live.route.silent")}</span>;
  return (
    <span className="flex flex-col gap-x-3 sm:flex-row sm:items-baseline">
      <span className="flex flex-wrap gap-x-2 text-slate-100 sm:min-w-[7.5rem]">
        {h.addresses.map((a) => (
          <span key={a}>{a}</span>
        ))}
      </span>
      <span className="flex flex-wrap gap-x-2 text-slate-400 [&>span]:whitespace-nowrap">
        <span>{fmtMs(h.rtt_ms)}</span>
        {h.answered < h.sent ? <span>{t("live.route.answers", { n: h.answered, of: h.sent })}</span> : null}
        {h.target ? <span>{t("live.route.isTarget")}</span> : null}
      </span>
    </span>
  );
}

function Hops({ run, normal, diff }: { run: RouteRun; normal: RouteRun | null; diff: RouteDiff | null }) {
  const { t } = useTranslation();
  const ends = [routeLength(run), normal ? routeLength(normal) : 0] as const;
  const later = (n: number) => {
    const [a, b] = [normal?.hops[n - 1]?.rtt_ms, run.hops[n - 1]?.rtt_ms];
    return diff?.slower_from && n >= diff.slower_from && a != null && b != null && b > a ? `+${fmtMs(b - a)}` : "";
  };
  return (
    <table className="w-full text-left text-xs tabular-nums [&_td]:py-1 [&_td]:pr-3 [&_td]:align-top [&_th]:py-1 [&_th]:pr-3 [&_th]:font-normal" data-testid="route-hops">
      <thead className="text-slate-400">
        <tr>
          <th className="w-8 pl-1">{t("live.route.hop")}</th>
          {normal ? <th>{t("live.route.normal")}</th> : null}
          <th title={t("live.route.hint")}>{t("live.route.current")}</th>
          {normal ? <th className="w-16">{t("live.route.change")}</th> : null}
        </tr>
      </thead>
      <tbody>
        {Array.from({ length: Math.max(...ends, 1) }, (_, i) => i + 1).map((n) => {
          const other = !!diff?.different.includes(n);
          return (
            <tr key={n} className={cn("border-t border-bg-3", other ? "bg-state-degraded/10" : "")} data-testid={`route-hop-${n}`} data-different={other}>
              <td className="pl-1 text-slate-400">{n}</td>
              {normal ? (
                <td>
                  <Cell h={normal.hops[n - 1]} end={ends[1]} />
                </td>
              ) : null}
              <td>
                <Cell h={run.hops[n - 1]} end={ends[0]} />
              </td>
              {normal ? <td className="whitespace-nowrap text-state-degraded">{other ? t("live.route.different") : later(n)}</td> : null}
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

function Result({ run, view, against, lines }: { run: RouteRunView; view: RouteView; against: RouteRun | null; lines: number }) {
  const { t, i18n } = useTranslation();
  const kept = t(view.auto ? "live.route.auto" : "live.route.byHand");
  const itself = view.normals.some((n) => n.id === run.id);
  const [first, ...rest] = itself ? [t("live.route.isNormal", { how: kept })] : routeSays(t, run, against, run.diff);
  const trouble = !routeEnd(run) || (!!against && !!run.diff && (run.diff.first > 0 || run.diff.slower));
  const told = (what: string, r: RouteRun) => `${what} ${fmtStampDateTime(r.at, i18n.language)} · ${t("live.route.hops", { n: routeLength(r) })}${routeEnd(r) ? ` · ${fmtMs(routeEnd(r)?.rtt_ms)}` : ""}`;
  return (
    <div className="space-y-2" data-testid="route-result" data-run={run.id} data-first={run.diff?.first ?? ""}>
      <div className="space-y-0.5">
        {first ? (
          <p className={cn("text-sm font-semibold", trouble ? "text-state-degraded" : "text-slate-100")} data-testid="route-says">
            {[first, ...rest].join(t("live.route.join"))}
          </p>
        ) : null}
        <p className="flex flex-wrap gap-x-4 text-xs tabular-nums text-slate-400">
          {against ? <span data-testid="route-normal">{[told(t("live.route.normal"), against), kept, ...(against.line ? [against.line.name] : [])].join(" · ")}</span> : null}
          <span>{told(t("live.route.current"), run)}</span>
          <span data-testid="route-line" data-state={run.line_state}>
            {lineSays(t, run)}
          </span>
          {lines > 1 && run.line_state !== "inside" ? <span>{t("live.route.fromHere")}</span> : null}
        </p>
        {!view.normals.length ? (
          <p className="text-xs text-slate-400" data-testid="route-no-normal">
            {t("live.route.noNormal")}
          </p>
        ) : view.stale ? (
          <p className="text-xs text-state-degraded" data-testid="route-stale">
            {t(view.auto ? "live.route.staleAuto" : "live.route.stale")}
          </p>
        ) : null}
      </div>
      <Hops run={run} normal={against} diff={run.diff} />
    </div>
  );
}

export function RoutePanel({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const role = roleFor(useSession().data, ws);
  const can = role === "admin" || role === "operator";
  const { params } = useHashRoute();
  const asked = params.get("target") ?? "";
  const q = useRoutes(can ? ws : undefined, asked);
  const act = useRouteActions(ws);
  const targets = q.data?.targets ?? [];
  const target = targets.find((x) => x.key === asked);
  // The address says what is shown, so it can be linked and survives a reload.
  const firstKey = targets[0]?.key;
  useEffect(() => {
    if (q.data && !target && firstKey) setParam("target", firstKey);
  }, [q.data, target, firstKey]);
  const [picked, setPicked] = useState("");
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    setPicked("");
    act.trace.reset();
    act.normal.reset();
    // The mutations themselves are stable.
  }, [asked]);
  useEffect(() => {
    if (!copied) return;
    const id = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(id);
  }, [copied]);

  const view = q.data?.target ?? null;
  const normals = view?.normals ?? [];
  const isNormal = (r: RouteRun) => normals.some((n) => n.id === r.id);
  const traced = view?.runs ?? [];
  // The normal ones are no records: kept by the server, or older than those.
  const runs: RouteRunView[] = [...traced, ...normals.filter((n) => !traced.some((r) => r.id === n.id)).map((n) => ({ ...n, diff: null }))].sort((a, b) => b.at.localeCompare(a.at));
  const run = runs.find((r) => r.id === picked) ?? traced[0] ?? runs[0];
  const against = run && !isNormal(run) ? (normals.find((n) => n.id === run.against) ?? null) : null;
  // One kept by the server can be marked as well, to keep it.
  const marked = !!run && !!view && !view.auto && isNormal(run);
  const normalName = t("live.route.isNormal", { how: t(view?.auto ? "live.route.auto" : "live.route.byHand") });
  const busy = act.trace.isPending;
  const short = (r: RouteRunView) => (isNormal(r) ? normalName : !routeEnd(r) ? t("live.route.shortUnreached") : !r.diff ? "" : r.diff.first ? t("live.route.from", { n: r.diff.first }) : t("live.route.shortSame"));

  let body: React.ReactNode;
  if (!can) body = <p className="text-xs text-slate-400">{t("live.route.operatorOnly")}</p>;
  else if (q.error) body = <ErrorText error={q.error} />;
  else if (!q.data) body = <p className="text-xs text-slate-400">{t("live.status.loading")}</p>;
  else if (!targets.length)
    body = (
      <p className="text-xs text-slate-400" data-testid="route-none">
        {t("live.route.none")}
      </p>
    );
  else
    body = (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <label className="flex min-w-0 max-w-full items-center gap-1.5 text-slate-400">
            <span className="shrink-0">{t("live.route.target")}</span>
            <select className="h-7 min-w-0 rounded border border-bg-3 bg-bg-1 px-1 text-xs text-slate-200" value={asked} disabled={busy} onChange={(e) => setParam("target", e.target.value)} data-testid="route-target">
              {TRACED_GROUPS.map((g) => {
                const of = targets.filter((x) => x.group === g);
                return of.length ? (
                  <optgroup key={g} label={t(`live.route.group.${g}` as "live.route.group.server")}>
                    {of.map((x) => (
                      <option key={x.key} value={x.key}>
                        {x.name === x.address ? x.name : `${x.name} (${x.address})`}
                      </option>
                    ))}
                  </optgroup>
                ) : null;
              })}
            </select>
          </label>
          <button type="button" className={btn} disabled={!target || busy} onClick={() => act.trace.mutate(asked, { onSuccess: () => setPicked("") })} data-testid="route-run">
            <Play className="h-3.5 w-3.5" aria-hidden />
            {t(busy ? "live.route.running" : "live.route.run")}
          </button>
          {run ? (
            <Fragment>
              <button
                type="button"
                className={btn}
                disabled={busy || act.normal.isPending || (!routeEnd(run) && !marked)}
                onClick={() => act.normal.mutate({ target: asked, run: marked ? "" : run.id })}
                data-testid="route-set-normal"
              >
                <Flag className="h-3.5 w-3.5" aria-hidden />
                {t(marked ? "live.route.unsetNormal" : "live.route.setNormal")}
              </button>
              <button type="button" className={btn} onClick={() => void copyText(routeCopy(t, target?.name ?? run.name, run, against, run.diff)).then(setCopied)} data-testid="route-copy">
                <Copy className="h-3.5 w-3.5" aria-hidden />
                {t(copied ? "live.route.copied" : "live.route.copy")}
              </button>
            </Fragment>
          ) : null}
        </div>
        {act.trace.error || act.normal.error ? <ErrorText error={act.trace.error ?? act.normal.error} /> : null}
        {!run || !view ? (
          <p className="text-xs text-slate-400" data-testid="route-no-runs">
            {view ? t("live.route.noRuns") : t("live.status.loading")}
          </p>
        ) : (
          <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 xl:grid-cols-[minmax(0,1fr)_20rem]">
            <Result run={run} view={view} against={against} lines={q.data.lines} />
            <section>
              <h3 className="mb-1 text-xs font-semibold text-slate-300">{t("live.route.records")}</h3>
              <ul className="max-h-[60vh] space-y-0.5 overflow-y-auto text-xs tabular-nums" data-testid="route-records">
                {runs.map((r) => (
                  <li key={r.id}>
                    <button
                      type="button"
                      aria-pressed={r.id === run.id}
                      className={cn("flex w-full flex-wrap gap-x-2 rounded px-2 py-1 text-left hover:bg-bg-2", r.id === run.id ? "bg-bg-2 text-slate-100" : "text-slate-300")}
                      onClick={() => setPicked(r.id)}
                      data-testid={`route-record-${r.id}`}
                    >
                      <span>{fmtStampDateTime(r.at, i18n.language)}</span>
                      <span className="text-slate-400">{[t("live.route.hops", { n: routeLength(r) }), ...(routeEnd(r) ? [fmtMs(routeEnd(r)?.rtt_ms)] : [])].join(" · ")}</span>
                      <span className={isNormal(r) ? "text-sky-300" : short(r) === t("live.route.shortSame") ? "text-slate-400" : "text-state-degraded"}>{short(r)}</span>
                    </button>
                  </li>
                ))}
              </ul>
            </section>
          </div>
        )}
      </div>
    );
  return (
    <Panel testId="diag-route" title={t("proto.diag.tab.route")}>
      {body}
    </Panel>
  );
}
