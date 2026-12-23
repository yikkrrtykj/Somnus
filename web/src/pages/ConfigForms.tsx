import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { cn } from "@/lib/utils";
import { communityState, follow, lineRows, setFirewallVIP, setLineRows, setLineSearch, snmpCredential, switchEntries } from "./devices";

// UI-R2-F (O10): structured forms over the configuration draft. Every form
// edits the draft body (the same JSON the transaction saves, diffs,
// pre-flights and applies); nothing here writes to the server on its own,
// so Draft → Diff → Preflight → Apply → Revision and their gates are
// unchanged. Credentials are never typed into these forms: they go through
// the write-only password inputs of their module (DHCP, Feishu), which
// the save turns into {"$secret": …}; the server refuses plain values.

export type Obj = Record<string, unknown>;
export type Path = (string | number)[];

export function getAt(o: unknown, path: Path): unknown {
  let cur = o;
  for (const k of path) {
    if (cur === null || typeof cur !== "object") return undefined;
    cur = (cur as Record<string | number, unknown>)[k];
  }
  return cur;
}

// setAt returns a copy of o with value at path (objects and arrays on the
// way are copied, missing ones created); undefined deletes the key.
export function setAt(o: unknown, path: Path, value: unknown): unknown {
  if (!path.length) return value;
  const [k, ...rest] = path as [string | number, ...Path];
  const base: Record<string | number, unknown> | unknown[] = Array.isArray(o) ? [...o] : o && typeof o === "object" ? { ...(o as Obj) } : typeof k === "number" ? [] : {};
  const next = setAt((base as Record<string | number, unknown>)[k], rest, value);
  if (next === undefined && !Array.isArray(base)) delete (base as Obj)[k as string];
  else (base as Record<string | number, unknown>)[k] = next;
  return base;
}

export const arr = (v: unknown): Obj[] => (Array.isArray(v) ? (v.filter((x) => x && typeof x === "object") as Obj[]) : []);
const str = (v: unknown) => (typeof v === "string" ? v : typeof v === "number" ? String(v) : "");

export interface FormProps {
  body: Obj;
  patch: (path: Path, value: unknown) => void;
  disabled?: boolean;
}

const input = "h-8 w-full rounded border border-bg-3 bg-bg-0 px-2 text-xs text-slate-200 disabled:opacity-60";

export function Field({ label, hint, children, wide }: { label: string; hint?: ReactNode; children: ReactNode; wide?: boolean }) {
  return (
    <label className={cn("block min-w-0 space-y-0.5 text-xs text-slate-400", wide && "sm:col-span-2")}>
      <span>{label}</span>
      {children}
      {hint ? <span className="block text-xs leading-snug text-slate-500">{hint}</span> : null}
    </label>
  );
}

export function Text({ body, patch, path, label, hint, placeholder, testId, wide, disabled }: FormProps & { path: Path; label: string; hint?: ReactNode; placeholder?: string; testId?: string; wide?: boolean }) {
  return (
    <Field label={label} hint={hint} wide={wide}>
      <input className={input} value={str(getAt(body, path))} placeholder={placeholder} disabled={disabled} onChange={(e) => patch(path, e.target.value === "" ? undefined : e.target.value)} data-testid={testId} />
    </Field>
  );
}

export function Num({ body, patch, path, label, hint, testId, disabled }: FormProps & { path: Path; label: string; hint?: ReactNode; testId?: string }) {
  const v = getAt(body, path);
  return (
    <Field label={label} hint={hint}>
      <input type="number" className={input} value={typeof v === "number" ? String(v) : ""} disabled={disabled} onChange={(e) => patch(path, e.target.value === "" ? undefined : Number(e.target.value))} data-testid={testId} />
    </Field>
  );
}

export function Toggle({ body, patch, path, label, hint, testId, disabled }: FormProps & { path: Path; label: string; hint?: ReactNode; testId?: string }) {
  return (
    <label className="flex items-start gap-2 text-xs text-slate-300 sm:col-span-2">
      <input type="checkbox" className="mt-0.5" checked={getAt(body, path) === true} disabled={disabled} onChange={(e) => patch(path, e.target.checked)} data-testid={testId} />
      <span>
        {label}
        {hint ? <span className="block text-xs text-slate-500">{hint}</span> : null}
      </span>
    </label>
  );
}

export function Choice({ body, patch, path, label, options, hint, testId, disabled }: FormProps & { path: Path; label: string; options: [string, string][]; hint?: ReactNode; testId?: string }) {
  return (
    <Field label={label} hint={hint}>
      <select className={input} value={str(getAt(body, path))} disabled={disabled} onChange={(e) => patch(path, e.target.value === "" ? undefined : e.target.value)} data-testid={testId}>
        {options.map(([v, l]) => (
          <option key={v} value={v}>
            {l}
          </option>
        ))}
      </select>
    </Field>
  );
}

// Lines: a list of strings edited one per line.
export function Lines({ body, patch, path, label, hint, testId, rows = 4, disabled }: FormProps & { path: Path; label: string; hint?: ReactNode; testId?: string; rows?: number }) {
  const v = getAt(body, path);
  const text = Array.isArray(v) ? v.map(str).join("\n") : "";
  return (
    <Field label={label} hint={hint} wide>
      <textarea
        className="w-full rounded border border-bg-3 bg-bg-0 px-2 py-1 font-mono text-xs text-slate-200"
        rows={rows}
        value={text}
        disabled={disabled}
        spellCheck={false}
        onChange={(e) => {
          const xs = e.target.value.split("\n").map((x) => x.trim());
          patch(path, xs.some(Boolean) ? xs.filter((x, i) => x || i < xs.length - 1) : undefined);
        }}
        onBlur={(e) => {
          const xs = e.target.value
            .split("\n")
            .map((x) => x.trim())
            .filter(Boolean);
          patch(path, xs.length ? xs : undefined);
        }}
        data-testid={testId}
      />
    </Field>
  );
}

// WordList: a short list of words on one line, parted by commas.
export function WordList({ body, patch, path, label, hint, placeholder, testId, disabled }: FormProps & { path: Path; label: string; hint?: ReactNode; placeholder?: string; testId?: string }) {
  const words = (s: string) => s.split(/[\s,;\uff0c\u3001\uff1b]+/).filter(Boolean);
  const v = getAt(body, path);
  const saved = Array.isArray(v) ? v.map(str).join(", ") : "";
  const [typed, setTyped] = useState<string | null>(null);
  return (
    <Field label={label} hint={hint} wide>
      <input
        className={input}
        // The text as typed, so a comma can be typed before the next word.
        value={typed ?? saved}
        placeholder={placeholder}
        disabled={disabled}
        onChange={(e) => {
          setTyped(e.target.value);
          const xs = words(e.target.value);
          patch(path, xs.length ? xs : undefined);
        }}
        onBlur={() => setTyped(null)}
        data-testid={testId}
      />
    </Field>
  );
}

export interface Column {
  key: string;
  label: string;
  type?: "text" | "number" | "select";
  options?: [string, string][];
  width?: string;
  placeholder?: string;
}

// A list of records as an editable table: add, edit, remove rows.
// only: the table edits the rows it matches and keeps the others as they
// are (RC.4 E3: the game servers are the "server" gateways); orderable:
// rows can be moved (the order is the order they are shown in).
export function Table({ body, patch, path, only, ...table }: FormProps & { path: Path; only?: (r: Obj) => boolean } & Omit<TableProps, "rows" | "setRows">) {
  const all = arr(getAt(body, path));
  const rows = only ? all.filter(only) : all;
  return <EditTable {...table} rows={rows} setRows={(next) => patch(path, only ? [...all.filter((r) => !only(r)), ...next] : next)} />;
}

interface TableProps {
  rows: Obj[];
  setRows: (next: Obj[]) => void;
  columns: Column[];
  testId: string;
  emptyText: string;
  // Without a new row the table only edits the rows it has.
  newRow?: Obj;
  orderable?: boolean;
  disabled?: boolean;
}

export function EditTable({ rows, setRows, columns, testId, emptyText, newRow, orderable, disabled }: TableProps) {
  const { t } = useTranslation();
  const move = (i: number, by: number) => {
    const j = i + by;
    if (j < 0 || j >= rows.length) return;
    const next = [...rows];
    [next[i], next[j]] = [next[j] as Obj, next[i] as Obj];
    setRows(next);
  };
  return (
    <div className="sm:col-span-2" data-testid={testId} data-rows={rows.length}>
      <div className="overflow-x-auto rounded border border-bg-3">
        <table className="w-full min-w-[36rem] text-xs">
          <thead className="bg-bg-2 text-xs text-slate-400">
            <tr>
              {columns.map((c) => (
                <th key={c.key} className="px-1.5 py-1 text-left font-normal" style={c.width ? { width: c.width } : undefined}>
                  {c.label}
                </th>
              ))}
              {newRow ? <th className={orderable ? "w-20" : "w-8"} /> : null}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => (
              <tr key={i} className="border-t border-bg-3" data-testid={`${testId}-row-${i}`}>
                {columns.map((c) => (
                  <td key={c.key} className="px-1 py-0.5">
                    {c.type === "select" ? (
                      <select className={input} value={str(r[c.key])} disabled={disabled} onChange={(e) => setRows(rows.map((x, j) => (j === i ? (setAt(x, [c.key], e.target.value || undefined) as Obj) : x)))}>
                        {(c.options ?? []).map(([v, l]) => (
                          <option key={v} value={v}>
                            {l}
                          </option>
                        ))}
                      </select>
                    ) : (
                      <input
                        className={input}
                        type={c.type === "number" ? "number" : "text"}
                        value={str(r[c.key])}
                        placeholder={c.placeholder}
                        disabled={disabled}
                        aria-label={c.label}
                        onChange={(e) =>
                          setRows(rows.map((x, j) => (j === i ? (setAt(x, [c.key], e.target.value === "" ? undefined : c.type === "number" ? Number(e.target.value) : e.target.value) as Obj) : x)))
                        }
                        data-testid={`${testId}-${i}-${c.key}`}
                      />
                    )}
                  </td>
                ))}
                {newRow ? (
                  <td className="whitespace-nowrap px-1 text-right">
                    {orderable ? (
                      <>
                        <button type="button" className="rounded p-1 text-slate-400 hover:bg-bg-2 disabled:opacity-30" disabled={disabled || i === 0} onClick={() => move(i, -1)} aria-label={t("config.form.moveUp")} title={t("config.form.moveUp")} data-testid={`${testId}-${i}-up`}>
                          <ArrowUp className="h-3.5 w-3.5" aria-hidden />
                        </button>
                        <button type="button" className="rounded p-1 text-slate-400 hover:bg-bg-2 disabled:opacity-30" disabled={disabled || i === rows.length - 1} onClick={() => move(i, 1)} aria-label={t("config.form.moveDown")} title={t("config.form.moveDown")} data-testid={`${testId}-${i}-down`}>
                          <ArrowDown className="h-3.5 w-3.5" aria-hidden />
                        </button>
                      </>
                    ) : null}
                    <button type="button" className="rounded p-1 text-slate-400 hover:bg-bg-2 hover:text-state-critical disabled:opacity-50" data-testid={`${testId}-${i}-remove`} disabled={disabled} onClick={() => setRows(rows.filter((_, j) => j !== i))} aria-label={t("config.form.remove")} title={t("config.form.remove")}>
                      <Trash2 className="h-3.5 w-3.5" aria-hidden />
                    </button>
                  </td>
                ) : null}
              </tr>
            ))}
            {!rows.length ? (
              <tr>
                <td className="px-2 py-2 text-slate-500" colSpan={columns.length + 1}>
                  {emptyText}
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
      {newRow ? (
        <button type="button" className="mt-1 inline-flex h-7 items-center gap-1 rounded border border-bg-3 px-2 text-xs text-slate-300 hover:bg-bg-2 disabled:opacity-50" disabled={disabled} onClick={() => setRows([...rows, { ...newRow }])} data-testid={`${testId}-add`}>
          <Plus className="h-3.5 w-3.5" aria-hidden />
          {t("config.form.add")}
        </button>
      ) : null}
    </div>
  );
}

export function Section({ title, note, children, testId }: { title: string; note?: ReactNode; children: ReactNode; testId?: string }) {
  return (
    <section className="space-y-2 border-t border-bg-3 p-3" data-testid={testId}>
      <header>
        <h3 className="text-sm font-semibold text-slate-100">{title}</h3>
        {note ? <p className="text-xs text-slate-500">{note}</p> : null}
      </header>
      <div className="grid max-w-4xl grid-cols-1 gap-x-4 gap-y-2 sm:grid-cols-2">{children}</div>
    </section>
  );
}

// ---- Modules --------------------------------------------------------------

const TZ_EXAMPLE = "Asia/Shanghai";

export function BasicsForm(p: FormProps) {
  const { t } = useTranslation();
  return (
    <Section title={t("config.mod.basics")} testId="form-basics">
      <Text {...p} path={["basics", "event_name"]} label={t("config.form.eventName")} testId="form-event-name" />
      <Text {...p} path={["basics", "timezone"]} label={t("config.form.timezone")} placeholder={TZ_EXAMPLE} />
      <Choice
        {...p}
        path={["bigscreen", "language"]}
        label={t("config.form.screenLanguage")}
        options={[
          ["zh-CN", "中文"],
          ["en-US", "English"],
        ]}
      />
    </Section>
  );
}

// The entries that a V1 import writes for a line or a firewall follow
// what its page says (devices.ts).
const following = (p: FormProps): FormProps => ({ ...p, patch: (path, value) => p.patch([], follow(p.body, setAt(p.body, path, value) as Obj)) });

const WAN_KEYWORDS = "telecom, telcom, unicom, isp, wan";

export function ISPForm(form: FormProps) {
  const { t } = useTranslation();
  const p = following(form);
  const rows = lineRows(p.body);
  const setRows = (next: Obj[]) => form.patch([], setLineRows(form.body, next));
  const vip = str(getAt(p.body, ["infra", "firewall", "vip"]));
  const auto = getAt(p.body, ["infra", "isp", "auto_discovery"]) === true;
  const roles: [string, string][] = [
    ["", t("config.form.lineRoles.independent")],
    ["active", t("config.form.lineRoles.active")],
    ["standby", t("config.form.lineRoles.standby")],
  ];
  const others = (c: Obj) => c.isp === "*";
  return (
    <>
      <Section title={t("config.mod.isp")} note={t("config.form.ispNote")} testId="form-isp">
        {vip ? null : (
          <p className="text-xs text-state-degraded sm:col-span-2" data-testid="form-isp-no-firewall">
            {t("config.form.noFirewallYet")}
          </p>
        )}
        <EditTable
          rows={rows}
          setRows={setRows}
          disabled={p.disabled}
          testId="form-isp-lines"
          emptyText={t("config.form.noLines")}
          newRow={{ name: "" }}
          columns={[
            { key: "name", label: t("config.form.lineName"), placeholder: "WAN1", width: "9rem" },
            { key: "down_mbps", label: t("config.form.downMbps"), type: "number", width: "5rem" },
            { key: "up_mbps", label: t("config.form.upMbps"), type: "number", width: "5rem" },
            { key: "wan_ip", label: t("config.form.wanIp"), placeholder: t("config.form.wanIpPh"), width: "10rem" },
            { key: "role", label: t("config.form.lineRole"), type: "select", options: roles, width: "5rem" },
          ]}
        />
        {arr(getAt(p.body, ["infra", "isp", "capacity"])).some(others) ? (
          <Table
            {...p}
            path={["infra", "isp", "capacity"]}
            only={others}
            testId="form-isp-others"
            emptyText=""
            newRow={undefined}
            columns={[
              { key: "down_mbps", label: t("config.form.othersDown"), type: "number" },
              { key: "up_mbps", label: t("config.form.othersUp"), type: "number" },
            ]}
          />
        ) : null}
      </Section>
      <details className="border-t border-bg-3" open={rows.some((r) => !!r.metric_ifindex) || undefined} data-testid="form-isp-manual">
        <summary className="cursor-pointer p-3 text-xs text-slate-300">{t("config.form.lineManual")}</summary>
        <div className="grid max-w-4xl grid-cols-1 gap-2 px-3 pb-3">
          <Toggle
            {...p}
            patch={(_, on) => form.patch([], setLineSearch(form.body, on === true))}
            path={["infra", "isp", "auto_discovery"]}
            disabled={p.disabled || (!vip && !auto)}
            label={t("config.form.lineSearchOn")}
            testId="form-isp-auto"
          />
          <WordList {...p} path={["infra", "isp", "wan_keywords"]} label={t("config.form.wanKeywords")} hint={t("config.form.wanKeywordsHint")} placeholder={WAN_KEYWORDS} testId="form-isp-keywords" />
          <EditTable
            rows={rows}
            setRows={setRows}
            disabled={p.disabled}
            testId="form-isp-fixed"
            emptyText={t("config.form.noLines")}
            columns={[
              { key: "name", label: t("config.form.lineName") },
              { key: "gateway", label: t("config.form.gateway"), placeholder: "203.0.113.1" },
              { key: "metric_target", label: t("config.form.metricTarget"), placeholder: t("config.form.metricTargetPh") },
              { key: "metric_ifindex", label: t("config.form.ifIndex"), type: "number", width: "6rem" },
            ]}
          />
        </div>
      </details>
    </>
  );
}

export function FirewallForm({ community, ...form }: FormProps & { community: ReactNode }) {
  const { t } = useTranslation();
  const p = following(form);
  const fw = getAt(p.body, ["infra", "firewall"]);
  return (
    <Section title={t("config.mod.firewall")} note={t("config.form.firewallNote")} testId="form-firewall">
      {!fw ? (
        <button type="button" className="h-8 rounded border border-bg-3 px-2 text-xs text-slate-200 hover:bg-bg-2 sm:col-span-2" disabled={p.disabled} onClick={() => p.patch(["infra", "firewall"], { name: "", vip: "", ha_mode: "none", units: [] })} data-testid="form-firewall-add">
          {t("config.form.addFirewall")}
        </button>
      ) : (
        <>
          <Text {...p} path={["infra", "firewall", "name"]} label={t("config.form.name")} />
          <Text {...p} patch={(_, vip) => form.patch([], setFirewallVIP(form.body, typeof vip === "string" ? vip.trim() : ""))} path={["infra", "firewall", "vip"]} testId="form-fw-vip" label={t("config.form.vip")} />
          <Choice
            {...p}
            path={["infra", "firewall", "ha_mode"]}
            label={t("config.form.haMode")}
            options={[
              ["none", t("config.form.haModes.none")],
              ["active_standby", t("config.form.haModes.active_standby")],
              ["active_active", t("config.form.haModes.active_active")],
            ]}
          />
          <Table
            {...p}
            path={["infra", "firewall", "units"]}
            testId="form-fw-units"
            emptyText={t("config.form.noUnits")}
            newRow={{ name: "", address: "" }}
            columns={[
              { key: "name", label: t("config.form.name") },
              { key: "address", label: t("config.form.address") },
            ]}
          />
          <div className="text-xs sm:col-span-2">
            <span className="block pb-0.5 text-slate-400">{t("config.sw.community")}</span>
            {community}
          </div>
        </>
      )}
    </Section>
  );
}

export function VLANForm(p: FormProps) {
  const { t } = useTranslation();
  return (
    <Section title={t("config.mod.vlan")} note={t("config.form.vlanNote")} testId="form-vlan">
      <Toggle {...p} path={["business_vlan", "enabled"]} label={t("config.form.vlanEnabled")} testId="form-vlan-enabled" />
      <Table
        {...p}
        path={["infra", "business_vlans"]}
        testId="form-vlans"
        emptyText={t("config.form.noVlans")}
        newRow={{ name: "", purpose: "player", target: "", vlan: 0 }}
        columns={[
          { key: "vlan", label: "VLAN", type: "number", width: "5rem" },
          { key: "name", label: t("config.form.name") },
          { key: "purpose", label: t("config.form.purpose"), type: "select", options: ["player", "production", "media", "server", "ob", "other"].map((k) => [k, t(`config.form.purposes.${k}` as "config.form.purposes.player")]) },
          { key: "target", label: t("config.form.sviDevice") },
        ]}
      />
    </Section>
  );
}

export function RemoteOBForm(p: FormProps) {
  const { t } = useTranslation();
  // The far side of a tunnel is one of the remote devices below, by name.
  const remotes = arr(getAt(p.body, ["infra", "gateways"])).filter((g) => g.kind === "remote");
  const used = arr(getAt(p.body, ["infra", "tunnels"])).map((x) => str(x.remote_target));
  const names = [...new Set([...remotes.map((g) => str(g.name)), ...used])].filter(Boolean);
  return (
    <Section title={t("config.mod.remote_ob")} testId="form-remote-ob">
      <Toggle {...p} path={["remote_ob", "enabled"]} label={t("config.form.remoteObEnabled")} testId="form-remote-ob-enabled" />
      <Table
        {...p}
        path={["infra", "tunnels"]}
        testId="form-tunnels"
        emptyText={t("config.form.noTunnels")}
        newRow={{ name: "", target: "", interface: "" }}
        columns={[
          { key: "name", label: t("config.form.name") },
          { key: "target", label: t("config.form.tunnelDevice") },
          { key: "interface", label: t("config.form.interface"), placeholder: "tunnel.1" },
          { key: "configured_isp", label: t("config.form.configuredIsp") },
          { key: "remote_target", label: t("config.form.remoteTarget"), type: "select", options: [["", t("config.form.remoteNone")], ...names.map((n): [string, string] => [n, n])] },
        ]}
      />
      <p className="pt-1 text-xs text-slate-400 sm:col-span-2">{t("config.form.remotesNote")}</p>
      <Table
        {...p}
        path={["infra", "gateways"]}
        testId="form-remotes"
        emptyText={t("config.form.noRemotes")}
        newRow={{ name: "", kind: "remote", address: "" }}
        only={(r) => r.kind === "remote"}
        columns={[
          { key: "name", label: t("config.form.name") },
          { key: "address", label: t("config.sv.ip") },
        ]}
      />
    </Section>
  );
}

export function WirelessForm(p: FormProps) {
  const { t } = useTranslation();
  const w = getAt(p.body, ["infra", "wireless"]);
  return (
    <Section title={t("config.mod.wireless")} testId="form-wireless">
      {!w ? (
        <button type="button" className="h-8 rounded border border-bg-3 px-2 text-xs text-slate-200 hover:bg-bg-2 sm:col-span-2" disabled={p.disabled} onClick={() => p.patch(["infra", "wireless"], { enabled: false })}>
          {t("config.form.addWireless")}
        </button>
      ) : (
        <>
          <Toggle {...p} path={["infra", "wireless", "enabled"]} label={t("config.form.wirelessEnabled")} />
          <Text {...p} path={["infra", "wireless", "controller"]} label={t("config.form.controller")} />
          <Lines {...p} path={["infra", "wireless", "sites"]} label={t("config.form.sites")} rows={2} />
          <Lines {...p} path={["infra", "wireless", "ap_ranges"]} label={t("config.form.apRanges")} rows={2} />
        </>
      )}
    </Section>
  );
}

export function PlayersForm(p: FormProps) {
  const { t } = useTranslation();
  return (
    <Section title={t("config.mod.players")} note={t("config.form.playersNote")} testId="form-players">
      <Toggle {...p} path={["monitor", "players", "enabled"]} label={t("config.form.playersEnabled")} testId="form-players-enabled" />
      <Lines {...p} path={["monitor", "players", "static"]} label={t("config.form.staticSeats")} hint={t("config.form.staticSeatsHint")} rows={6} testId="form-static-seats" />
      <Lines {...p} path={["monitor", "players", "wired_cidrs"]} label={t("config.form.wiredCidrs")} rows={2} />
      <Lines {...p} path={["monitor", "players", "wireless_cidrs"]} label={t("config.form.wirelessCidrs")} rows={2} />
      <details className="sm:col-span-2" data-testid="form-players-advanced">
        <summary className="cursor-pointer text-xs text-slate-400">{t("config.form.advanced")}</summary>
        <div className="mt-2 grid gap-2 sm:grid-cols-2">
          <Num {...p} path={["monitor", "players", "offline_grace_seconds"]} label={t("config.form.offlineGrace")} hint={t("config.form.offlineGraceHint")} testId="form-offline-grace" />
        </div>
      </details>
    </Section>
  );
}

// Credential status: which secrets that a page asks for are set (never
// their values).
export const SECRET_PATHS: [string, Path][] = [
  ["dhcpPassword", ["diagnostics", "dhcp", "password"]],
  ["dhcpEnable", ["diagnostics", "dhcp", "enable_password"]],
  ["feishuWebhook", ["notifications", "feishu", "webhook"]],
  ["feishuSign", ["notifications", "feishu", "sign_secret"]],
];

// The communities typed on the switches and firewall pages.
function snmpSecretPaths(body: Obj): [string, Path][] {
  const at = (of: "switch" | "firewall"): Path => ["collection", "credentials", snmpCredential(body, of), "community"];
  return communityState(body, "firewall") === "same" ? [["snmp", at("switch")]] : [["snmp", at("switch")], ["snmpFirewall", at("firewall")]];
}

export function secretSet(body: Obj, path: Path): boolean {
  const v = getAt(body, path) as { $secret?: { set?: boolean; value?: string } } | undefined;
  return !!(v && typeof v === "object" && v.$secret && (v.$secret.set || v.$secret.value));
}

export function CredentialsForm({ body }: { body: Obj }) {
  const { t } = useTranslation();
  return (
    <Section title={t("config.mod.credentials")} note={t("config.form.credentialsNote")} testId="form-credentials">
      <ul className="space-y-1 text-xs sm:col-span-2">
        {[...SECRET_PATHS, ...snmpSecretPaths(body)].map(([id, path]) => (
          <li key={id} className="flex items-center justify-between gap-2 border-b border-bg-3 py-1" data-testid={`secret-${id}`} data-set={secretSet(body, path)}>
            <span className="text-slate-300">{t(`config.form.secret.${id}` as "config.form.secret.dhcpPassword")}</span>
            <span className={secretSet(body, path) ? "text-state-normal" : "text-slate-500"}>{secretSet(body, path) ? t("config.secretSet") : t("config.secretUnset")}</span>
          </li>
        ))}
      </ul>
    </Section>
  );
}

// ---- Module list and first-deploy steps ---------------------------------

export const MODULES = [
  "basics",
  "isp",
  "firewall",
  "switches",
  "vlan",
  "remote_ob",
  "wireless",
  "players",
  "layout",
  "dhcp",
  "feishu",
  "history",
  "ping",
  "credentials",
  "import",
  "json",
] as const;
export type Module = (typeof MODULES)[number];

// The module each pre-flight check belongs to (VB-10: a failed check says
// where to fix it).
export const CHECK_MODULE: Record<string, Module> = {
  basics: "basics",
  infra: "isp",
  collection: "switches",
  monitor: "switches",
  players: "players",
  remote_ob: "remote_ob",
  business_vlan: "vlan",
  bigscreen: "layout",
  notifications: "feishu",
  feishu: "feishu",
  diagnostics: "dhcp",
  dhcp: "dhcp",
  iperf: "json",
  credentials: "credentials",
  integrations: "credentials",
};

export function moduleOfCheck(id: string): Module | undefined {
  const base = id.split(/[.:/]/)[0] ?? id;
  return CHECK_MODULE[base];
}

// First deployment, in the field order: base data, lines, firewall,
// switches, VLAN, players, DHCP; then pre-flight, apply and monitoring on.
export const WIZARD: { id: string; module?: Module; done: (b: Obj) => boolean }[] = [
  { id: "basics", module: "basics", done: (b) => !!str(getAt(b, ["basics", "event_name"])) },
  { id: "isp", module: "isp", done: (b) => arr(getAt(b, ["infra", "isp", "lines"])).length > 0 },
  { id: "firewall", module: "firewall", done: (b) => !!getAt(b, ["infra", "firewall"]) },
  { id: "switches", module: "switches", done: (b) => (["core", "stage", "access"] as const).some((r) => switchEntries(b, r).length > 0) },
  { id: "vlan", module: "vlan", done: (b) => getAt(b, ["business_vlan", "enabled"]) === false || arr(getAt(b, ["infra", "business_vlans"])).length > 0 },
  { id: "players", module: "players", done: (b) => getAt(b, ["monitor", "players", "enabled"]) === true },
  { id: "dhcp", module: "dhcp", done: (b) => !!str(getAt(b, ["diagnostics", "dhcp", "kind"])) },
  { id: "preflight", done: () => false },
  { id: "apply", done: () => false },
  { id: "monitor", done: () => false },
];
