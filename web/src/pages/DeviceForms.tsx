import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { PingView } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { Num, Section, getAt, type FormProps } from "./ConfigForms";
import { badEntries, communityState, listedSwitches, serverRows, setServerRows, setSwitches, span, splitAddresses, switchEntries, isAddress, type Obj, type ServerRow, type SwitchRole } from "./devices";

// Switches and servers: each is filled in once (devices.ts), and what was
// found of it is shown beside the box.

const input = "h-8 w-full rounded border border-bg-3 bg-bg-0 px-2 text-xs text-slate-200 disabled:opacity-60";

interface Discovery {
  enabled: boolean;
  addresses: number;
  last_sweep_at?: string;
  switches: { address: string; name: string; role: "access" | "stage"; answering: boolean }[];
  unconfirmed: { address: string; name: string }[];
}

interface Device {
  address: string;
  name: string;
  silent: boolean;
}

// The box of one kind of switch. While it is typed in, every keystroke is
// applied to the draft as it was before the first one: a half typed address
// that is another switch's never moves that switch.
function SwitchBox({ body, patch, disabled, role, title, note, children }: FormProps & { role: SwitchRole; title: string; note: string; children: ReactNode }) {
  const { t } = useTranslation();
  const [edit, setEdit] = useState<{ from: Obj; text: string } | null>(null);
  const text = edit ? edit.text : switchEntries(body, role).join(", ");
  const bad = badEntries(role, splitAddresses(text));
  return (
    <div className="grid gap-x-8 gap-y-2 border-t border-bg-3 py-3 sm:grid-cols-[18rem_minmax(0,1fr)]" data-testid={`form-sw-${role}`}>
      <label className="block min-w-0">
        <span className="block text-sm font-semibold text-slate-100">{title}</span>
        <span className="block pb-1.5 text-xs text-slate-400">{note}</span>
        <textarea
          className="block w-full resize-y rounded border border-bg-3 bg-bg-0 px-2 py-1.5 text-sm tabular-nums text-slate-100 disabled:opacity-60"
          rows={Math.min(8, Math.max(1, Math.ceil(text.length / 30), text.split("\n").length))}
          value={text}
          disabled={disabled}
          spellCheck={false}
          onChange={(e) => {
            const from = edit?.from ?? body;
            setEdit({ from, text: e.target.value });
            patch([], setSwitches(from, role, splitAddresses(e.target.value)));
          }}
          onBlur={() => setEdit(null)}
          aria-invalid={bad.length > 0}
          data-testid={`form-sw-${role}-input`}
        />
        {bad.length ? (
          <span className="mt-1 block text-xs text-state-critical" data-testid={`form-sw-${role}-bad`}>
            {t(role === "core" ? "config.sw.badCore" : "config.sw.bad", { list: bad.join(", ") })}
          </span>
        ) : null}
      </label>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

function DeviceList({ devices }: { devices: Device[] }) {
  const { t } = useTranslation();
  return (
    <ul className="grid gap-x-8 gap-y-0.5 text-sm md:grid-cols-2">
      {devices.map((d) => (
        <li key={d.address} className="flex min-w-0 items-baseline gap-3" data-testid={`sw-${d.address}`} data-silent={d.silent}>
          <span className="w-36 truncate text-slate-100">{d.name || d.address}</span>
          {d.name ? <span className="tabular-nums text-slate-400">{d.address}</span> : null}
          {d.silent ? <span className="whitespace-nowrap font-semibold text-state-critical">{t("config.sw.silent")}</span> : null}
        </li>
      ))}
    </ul>
  );
}

// The SNMP community is write-only: the box is empty, and what is typed
// goes out sealed with the next save.
export function CommunityInput({ body, of, value, onChange, disabled }: { body: Obj; of: "switch" | "firewall"; value: string; onChange: (v: string) => void; disabled?: boolean }) {
  const { t } = useTranslation();
  const state = communityState(body, of);
  const hint = { set: t("config.sw.communitySet"), env: t("config.sw.communityEnv"), same: t("config.sw.fwCommunitySame"), unset: t("config.sw.communityUnset") }[state];
  return (
    <>
      <input
        type="password"
        autoComplete="new-password"
        maxLength={255}
        className={cn(input, "max-w-72")}
        value={value}
        disabled={disabled}
        aria-label={t("config.sw.community")}
        onChange={(e) => onChange(e.target.value)}
        data-testid={`form-community-${of}`}
        data-state={state}
      />
      <p className={cn("pt-1 text-xs", state === "unset" && !value ? "text-state-degraded" : "text-slate-400")} data-testid={`form-community-${of}-hint`}>
        {hint}
      </p>
    </>
  );
}

export function SwitchesForm({ ws, applied, community, ...p }: FormProps & { ws: string; applied: Obj; community: ReactNode }) {
  const { t } = useTranslation();
  const now = useNow();
  const pings = domainView<PingView>(useLive(ws), "ping", now).body?.targets ?? [];
  const q = useQuery({
    queryKey: ["collection-discovery", ws],
    queryFn: ({ signal }) => api<Discovery>("GET", `/api/v2/workspaces/${encodeURIComponent(ws)}/collection/discovery`, undefined, signal),
    refetchInterval: 10_000,
    retry: false,
  });
  const d = q.data;
  // The names and states are those of the applied configuration.
  const listed = listedSwitches(applied);
  const devices = (role: SwitchRole): Device[] => {
    const out = new Map<string, Device>();
    const add = (address: string, name: string, silent: boolean) => {
      const ping = pings.find((x) => x.address === address && (x.group === "core" || x.group === "stage" || x.group === "distribution"));
      const known = name || (ping && ping.name !== address ? ping.name : "");
      out.set(address, { address, name: known, silent: ping ? ping.state === "down" : silent });
    };
    for (const [a, r] of listed) if (r === role && isAddress(a)) add(a, "", false);
    if (role !== "core") for (const x of d?.switches ?? []) if (x.role === role && !listed.has(x.address)) add(x.address, x.name, !!d?.last_sweep_at && !x.answering);
    return [...out.values()].sort((a, b) => (span(a.address)?.[0] ?? 0) - (span(b.address)?.[0] ?? 0));
  };
  const box = (role: SwitchRole) => {
    const now = devices(role);
    const saved = switchEntries(applied, role);
    const entries = switchEntries(p.body, role);
    const pending = entries.some((e) => !saved.includes(e)) || saved.some((e) => !entries.includes(e));
    const searching = !pending && !!d?.enabled && !d.last_sweep_at && entries.some((e) => !isAddress(e));
    const head = searching ? t("config.sw.searching") : now.length ? t(role === "core" ? "config.sw.count" : "config.sw.found", { n: now.length }) : entries.length && !pending ? t("config.sw.none") : "";
    return (
      <SwitchBox {...p} role={role} title={t(`config.sw.${role}`)} note={t(`config.sw.${role}Note`)}>
        {head ? (
          <p className="pb-1 text-sm text-slate-400" data-testid={`form-sw-${role}-head`}>
            {head}
          </p>
        ) : null}
        <DeviceList devices={now} />
        {pending ? (
          <p className="pt-1 text-xs text-slate-400" data-testid={`form-sw-${role}-pending`}>
            {t("config.sw.pending")}
          </p>
        ) : null}
      </SwitchBox>
    );
  };
  return (
    <section data-testid="form-switches">
      <p className="pb-3 text-sm text-slate-400">{t("config.sw.note")}</p>
      <div className="grid gap-x-8 gap-y-2 border-t border-bg-3 py-3 sm:grid-cols-[18rem_minmax(0,1fr)]">
        <div>
          <h3 className="text-sm font-semibold text-slate-100">{t("config.sw.community")}</h3>
          <p className="text-xs text-slate-400">{t("config.sw.communityNote")}</p>
        </div>
        <div className="min-w-0">{community}</div>
      </div>
      {box("core")}
      {box("stage")}
      {box("access")}
      {d?.unconfirmed.length ? (
        <p className="border-t border-bg-3 py-3 text-sm text-slate-400" data-testid="discovery-unconfirmed">
          {t("config.sw.unconfirmed", { list: d.unconfirmed.map((x) => (x.name ? `${x.address} (${x.name})` : x.address)).join(", ") })}
        </p>
      ) : null}
      <ServersBox {...p} />
    </section>
  );
}

// The servers of the event screen, in its order. A device of an older
// configuration that is only pinged is listed below them until it is
// removed; new ones are added on the Ping page.
function ServersBox(p: FormProps) {
  const { t } = useTranslation();
  const all = serverRows(p.body);
  const rows = all.filter((r) => r.game);
  const others = all.filter((r) => !r.game);
  const set = (next: ServerRow[], rest = others) => p.patch([], setServerRows(p.body, [...next, ...rest]));
  const change = (i: number, v: Partial<ServerRow>) => set(rows.map((r, j) => (j === i ? { ...r, ...v } : r)));
  const move = (i: number, by: number) => {
    const next = [...rows];
    [next[i], next[i + by]] = [next[i + by] as ServerRow, next[i] as ServerRow];
    set(next);
  };
  const icon = "rounded p-1 text-slate-400 hover:bg-bg-2 disabled:opacity-30";
  return (
    <div className="grid gap-x-8 gap-y-2 border-t border-bg-3 py-3 sm:grid-cols-[18rem_minmax(0,1fr)]" data-testid="form-servers">
      <div>
        <h3 className="text-sm font-semibold text-slate-100">{t("config.sv.title")}</h3>
        <p className="text-xs text-slate-400">{t("config.sv.note")}</p>
      </div>
      <div className="min-w-0 max-w-2xl" data-testid="form-server-list" data-rows={rows.length}>
        {rows.map((r, i) => (
          <div key={i} className="grid grid-cols-[minmax(0,1fr)_8.5rem_auto] items-center gap-2 pb-1.5" data-testid={`form-server-list-row-${i}`}>
            <input className={input} value={r.name} disabled={p.disabled} aria-label={t("config.form.name")} placeholder={t("config.form.name")} onChange={(e) => change(i, { name: e.target.value })} data-testid={`form-server-list-${i}-name`} />
            <input className={input} value={r.address} disabled={p.disabled} aria-label={t("config.sv.ip")} placeholder={t("config.sv.ip")} onChange={(e) => change(i, { address: e.target.value.trim() })} data-testid={`form-server-list-${i}-address`} />
            <span className="whitespace-nowrap text-right">
              <button type="button" className={icon} disabled={p.disabled || i === 0} onClick={() => move(i, -1)} aria-label={t("config.form.moveUp")} title={t("config.form.moveUp")} data-testid={`form-server-list-${i}-up`}>
                <ArrowUp className="h-3.5 w-3.5" aria-hidden />
              </button>
              <button type="button" className={icon} disabled={p.disabled || i === rows.length - 1} onClick={() => move(i, 1)} aria-label={t("config.form.moveDown")} title={t("config.form.moveDown")} data-testid={`form-server-list-${i}-down`}>
                <ArrowDown className="h-3.5 w-3.5" aria-hidden />
              </button>
              <button type="button" className={cn(icon, "hover:text-state-critical")} disabled={p.disabled} onClick={() => set(rows.filter((_, j) => j !== i))} aria-label={t("config.form.remove")} title={t("config.form.remove")} data-testid={`form-server-list-${i}-remove`}>
                <Trash2 className="h-3.5 w-3.5" aria-hidden />
              </button>
            </span>
          </div>
        ))}
        <button
          type="button"
          className="inline-flex h-8 items-center gap-1 rounded border border-bg-3 px-2.5 text-xs text-slate-300 hover:bg-bg-2 disabled:opacity-50"
          disabled={p.disabled}
          onClick={() => set([...rows, { name: "", address: "", game: true }])}
          data-testid="form-server-list-add"
        >
          <Plus className="h-3.5 w-3.5" aria-hidden />
          {t("config.sv.add")}
        </button>
        {others.length ? (
          <div className="pt-4" data-testid="form-other-list" data-rows={others.length}>
            <p className="pb-1 text-xs text-slate-400">{t("config.sv.others")}</p>
            <ul>
              {others.map((r, i) => (
                <li key={i} className="flex items-baseline gap-3 text-sm" data-testid={`form-other-list-row-${i}`}>
                  <span className="w-36 truncate text-slate-100">{r.name || r.address}</span>
                  {r.name ? <span className="tabular-nums text-slate-400">{r.address}</span> : null}
                  <button type="button" className={cn(icon, "hover:text-state-critical")} disabled={p.disabled} onClick={() => set(rows, others.filter((_, j) => j !== i))} aria-label={t("config.form.remove")} title={t("config.form.remove")} data-testid={`form-other-list-${i}-remove`}>
                    <Trash2 className="h-3.5 w-3.5" aria-hidden />
                  </button>
                </li>
              ))}
            </ul>
          </div>
        ) : null}
      </div>
    </div>
  );
}

// When a reading turns yellow. The infrastructure section of an imported
// configuration has the same two numbers: they are kept alike.
export function LimitsForm(p: FormProps) {
  const { t } = useTranslation();
  const icmp = getAt(p.body, ["infra", "icmp"]);
  const form: FormProps = {
    ...p,
    patch: (path, value) => (icmp ? p.patch([], limits(p.body, path[path.length - 1] as string, value)) : p.patch(path, value)),
  };
  return (
    <Section title={t("config.mod.ping")} note={t("config.lim.note")} testId="form-ping">
      <Num {...form} path={["monitor", "loss_pct"]} label={t("config.form.lossPct")} testId="form-loss-pct" />
      <Num {...form} path={["monitor", "rtt_ms"]} label={t("config.form.rttMs")} testId="form-rtt-ms" />
    </Section>
  );
}

function limits(body: Obj, key: string, value: unknown): Obj {
  const infra = body.infra as Obj;
  return { ...body, monitor: { ...(body.monitor as Obj), [key]: value }, infra: { ...infra, icmp: { ...(infra.icmp as Obj), [key]: value } } };
}
