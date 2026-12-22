import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";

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
      {hint ? <span className="block text-[11px] leading-snug text-slate-500">{hint}</span> : null}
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
        {hint ? <span className="block text-[11px] text-slate-500">{hint}</span> : null}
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
export function Table({
  body,
  patch,
  path,
  columns,
  testId,
  emptyText,
  newRow,
  disabled,
  only,
  orderable,
}: FormProps & { path: Path; columns: Column[]; testId: string; emptyText: string; newRow: Obj; only?: (r: Obj) => boolean; orderable?: boolean }) {
  const { t } = useTranslation();
  const all = arr(getAt(body, path));
  const rows = only ? all.filter(only) : all;
  const setRows = (next: Obj[]) => {
    const merged = only ? [...all.filter((r) => !only(r)), ...next] : next;
    patch(path, merged);
  };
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
          <thead className="bg-bg-2 text-[11px] text-slate-400">
            <tr>
              {columns.map((c) => (
                <th key={c.key} className="px-1.5 py-1 text-left font-normal" style={c.width ? { width: c.width } : undefined}>
                  {c.label}
                </th>
              ))}
              <th className={orderable ? "w-20" : "w-8"} />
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
      <button type="button" className="mt-1 inline-flex h-7 items-center gap-1 rounded border border-bg-3 px-2 text-xs text-slate-300 hover:bg-bg-2 disabled:opacity-50" disabled={disabled} onClick={() => setRows([...rows, { ...newRow }])} data-testid={`${testId}-add`}>
        <Plus className="h-3.5 w-3.5" aria-hidden />
        {t("config.form.add")}
      </button>
    </div>
  );
}

export function Section({ title, note, children, testId }: { title: string; note?: ReactNode; children: ReactNode; testId?: string }) {
  return (
    <section className="space-y-2 rounded-md border border-bg-3 bg-bg-1 p-3" data-testid={testId}>
      <header>
        <h3 className="text-sm font-semibold text-slate-100">{title}</h3>
        {note ? <p className="text-[11px] text-slate-500">{note}</p> : null}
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
    <Section title={t("config.mod.basics")} note={t("config.form.basicsNote")} testId="form-basics">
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

export function ISPForm(p: FormProps) {
  const { t } = useTranslation();
  const roles: [string, string][] = [
    ["", t("config.form.lineRoles.independent")],
    ["active", t("config.form.lineRoles.active")],
    ["standby", t("config.form.lineRoles.standby")],
  ];
  return (
    <>
      <Section title={t("config.mod.isp")} note={t("config.form.ispNote")} testId="form-isp">
        <Table
          {...p}
          path={["infra", "isp", "lines"]}
          testId="form-isp-lines"
          emptyText={t("config.form.noLines")}
          newRow={{ name: "" }}
          columns={[
            { key: "name", label: t("config.form.lineName"), width: "8rem" },
            { key: "gateway", label: t("config.form.gateway"), placeholder: "203.0.113.1" },
            { key: "wan_ip", label: t("config.form.wanIp") },
            { key: "role", label: t("config.form.lineRole"), type: "select", options: roles, width: "6rem" },
            { key: "metric_target", label: t("config.form.metricTarget"), placeholder: t("config.form.metricTargetPh") },
            { key: "metric_ifindex", label: t("config.form.ifIndex"), type: "number", width: "5rem" },
          ]}
        />
      </Section>
      <Section title={t("config.form.servers")} note={t("config.form.serversNote")} testId="form-servers">
        <Table
          {...p}
          path={["infra", "gateways"]}
          testId="form-server-list"
          emptyText={t("config.form.noServers")}
          newRow={{ name: "", kind: "server", address: "" }}
          only={(r) => r.kind === "server"}
          orderable
          columns={[
            { key: "name", label: t("config.form.name"), width: "12rem" },
            { key: "address", label: t("config.form.address"), placeholder: "198.51.100.10" },
          ]}
        />
      </Section>
      <Section title={t("config.form.capacity")} note={t("config.form.capacityNote")} testId="form-isp-capacity">
        <Table
          {...p}
          path={["infra", "isp", "capacity"]}
          testId="form-capacity"
          emptyText={t("config.form.noCapacity")}
          newRow={{ isp: "", source: "contract" }}
          columns={[
            { key: "isp", label: t("config.form.lineName") },
            { key: "down_mbps", label: t("config.form.downMbps"), type: "number" },
            { key: "up_mbps", label: t("config.form.upMbps"), type: "number" },
          ]}
        />
      </Section>
    </>
  );
}

export function FirewallForm(p: FormProps) {
  const { t } = useTranslation();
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
          <Text {...p} path={["infra", "firewall", "vip"]} label={t("config.form.vip")} hint={t("config.form.vipHint")} />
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
        </>
      )}
    </Section>
  );
}

const KINDS = ["switch", "router", "firewall", "server", "ap", "unknown"];
const ROLES = ["core", "stage", "access", "firewall", "server", "ap", "other"];

interface Discovery {
  enabled: boolean;
  addresses: number;
  running: boolean;
  last_sweep_at?: string;
  switches: { address: string; name: string; last_seen_at: string; answering: boolean }[];
  unconfirmed: { address: string; name: string }[];
}

// What the applied ranges found (the draft's ranges only count once applied).
function FoundSwitches({ ws }: { ws: string }) {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["collection-discovery", ws],
    queryFn: ({ signal }) => api<Discovery>("GET", `/api/v2/workspaces/${encodeURIComponent(ws)}/collection/discovery`, undefined, signal),
    refetchInterval: 10_000,
    retry: false,
  });
  const d = q.data;
  if (!d) return null;
  const state = !d.enabled ? "off" : !d.last_sweep_at ? "searching" : "found";
  return (
    <div className="space-y-1 text-xs text-slate-300 sm:col-span-2" data-testid="discovery-result" data-state={state}>
      <p className="text-slate-400">{t(`config.form.discovery.${state}` as "config.form.discovery.found", { n: d.switches.length, total: d.addresses })}</p>
      {d.switches.length ? (
        <ul className="grid gap-x-4 gap-y-0.5 sm:grid-cols-2">
          {d.switches.map((x) => (
            <li key={x.address} className="flex gap-2">
              <span className="font-mono">{x.address}</span>
              <span className="min-w-0 truncate">{x.name}</span>
              {d.last_sweep_at && !x.answering ? <span className="text-state-degraded">{t("config.form.discovery.silent")}</span> : null}
            </li>
          ))}
        </ul>
      ) : null}
      {d.unconfirmed.length ? (
        <p className="text-slate-500" data-testid="discovery-unconfirmed">
          {t("config.form.discovery.unconfirmed")} {d.unconfirmed.map((x) => (x.name ? `${x.address} (${x.name})` : x.address)).join(", ")}
        </p>
      ) : null}
    </div>
  );
}

export function SwitchesForm({ ws, ...p }: FormProps & { ws: string }) {
  const { t } = useTranslation();
  const creds = Object.keys((getAt(p.body, ["collection", "credentials"]) as Obj | undefined) ?? {});
  const discovery = (getAt(p.body, ["collection", "discovery"]) as Obj | undefined) ?? {};
  // The ranges and their credential are one change: clearing the ranges
  // turns the search off.
  const patchRanges = (_: Path, ranges: unknown) => p.patch(["collection", "discovery"], ranges === undefined ? undefined : { ...discovery, ranges, credential: str(discovery.credential) || (creds[0] ?? "") });
  return (
    <>
      <Section title={t("config.form.discovery.title")} note={t("config.form.discovery.note")} testId="form-discovery">
        <Lines {...p} patch={patchRanges} path={["collection", "discovery", "ranges"]} label={t("config.form.discovery.ranges")} hint={t("config.form.discovery.rangesHint")} rows={3} testId="form-discovery-ranges" />
        {creds.length > 1 ? (
          <Field label={t("config.form.credential")}>
            <select className={input} value={str(discovery.credential)} disabled={p.disabled || !discovery.ranges} onChange={(e) => p.patch(["collection", "discovery", "credential"], e.target.value)}>
              {creds.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </select>
          </Field>
        ) : null}
        <FoundSwitches ws={ws} />
      </Section>
      <Section title={t("config.mod.switches")} note={t("config.form.switchesNote")} testId="form-switches">
        <Lines {...p} path={["collection", "allowed_cidrs"]} label={t("config.form.allowedCidrs")} hint={t("config.form.allowedCidrsHint")} rows={2} testId="form-allowed-cidrs" />
        <Table
          {...p}
          path={["collection", "targets"]}
          testId="form-devices"
          emptyText={t("config.form.noDevices")}
          newRow={{ address: "", kind: "switch", role: "access", credential: creds[0] ?? "", capabilities: ["ifmib", "lag", "entity", "stackwise", "optics", "lldp", "cdp", "fdb"] }}
          columns={[
            { key: "address", label: t("config.form.address") },
            { key: "kind", label: t("config.form.kind"), type: "select", options: KINDS.map((k) => [k, t(`config.form.kinds.${k}` as "config.form.kinds.switch")]) },
            { key: "role", label: t("config.form.role"), type: "select", options: ROLES.map((k) => [k, t(`config.form.roles.${k}` as "config.form.roles.core")]) },
            { key: "credential", label: t("config.form.credential"), type: "select", options: [["", "—"], ...creds.map((c): [string, string] => [c, c])] },
          ]}
        />
      </Section>
      <Section title={t("config.form.gateways")} note={t("config.form.gatewaysNote")} testId="form-gateways">
        <Table
          {...p}
          path={["infra", "gateways"]}
          testId="form-gateway-list"
          emptyText={t("config.form.noGateways")}
          newRow={{ name: "", kind: "core", address: "" }}
          only={(r) => r.kind !== "server"}
          columns={[
            { key: "name", label: t("config.form.name") },
            {
              key: "kind",
              label: t("config.form.kind"),
              type: "select",
              options: ["core", "distribution", "stage", "firewall_vip", "firewall_unit", "isp_gateway", "remote"].map((k) => [k, t(`config.form.gwKinds.${k}` as "config.form.gwKinds.core")]),
            },
            { key: "address", label: t("config.form.address") },
          ]}
        />
      </Section>
    </>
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
  return (
    <Section title={t("config.mod.remote_ob")} note={t("config.form.remoteObNote")} testId="form-remote-ob">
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
          { key: "remote_target", label: t("config.form.remoteTarget") },
        ]}
      />
    </Section>
  );
}

export function WirelessForm(p: FormProps) {
  const { t } = useTranslation();
  const w = getAt(p.body, ["infra", "wireless"]);
  return (
    <Section title={t("config.mod.wireless")} note={t("config.form.wirelessNote")} testId="form-wireless">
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
          {/* Production boundary: V2 AP auto target publication stays off
              (shown, never switched on from this form). */}
          <p className="text-[11px] text-slate-500 sm:col-span-2" data-testid="form-ap-publish-off">
            {t("config.form.apPublishOff", { state: getAt(p.body, ["infra", "wireless", "publish_targets"]) === true ? t("config.form.on") : t("config.form.off") })}
          </p>
        </>
      )}
    </Section>
  );
}

export function PingForm(p: FormProps) {
  const { t } = useTranslation();
  const jobs = ["infra-core-ping", "infra-dist-ping", "infra-fw-ping", "infra-fw-unit-ping", "infra-isp-ping", "infra-srv-ping"];
  return (
    <Section title={t("config.mod.ping")} note={t("config.form.pingNote")} testId="form-ping">
      <Table
        {...p}
        path={["monitor", "targets"]}
        testId="form-ping-targets"
        emptyText={t("config.form.noTargets")}
        newRow={{ job: "infra-core-ping", address: "", name: "" }}
        columns={[
          { key: "name", label: t("config.form.name") },
          { key: "address", label: t("config.form.address") },
          { key: "job", label: t("config.form.group"), type: "select", options: jobs.map((j) => [j, t(`config.form.jobs.${j}` as "config.form.jobs.infra-core-ping")]) },
        ]}
      />
      <Num {...p} path={["monitor", "loss_pct"]} label={t("config.form.lossPct")} hint={t("config.form.thresholdHint")} />
      <Num {...p} path={["monitor", "rtt_ms"]} label={t("config.form.rttMs")} hint={t("config.form.thresholdHint")} />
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

// Credential status: which write-only secrets are set (never their values).
export const SECRET_PATHS: [string, Path][] = [
  ["dhcpPassword", ["diagnostics", "dhcp", "password"]],
  ["dhcpEnable", ["diagnostics", "dhcp", "enable_password"]],
  ["feishuWebhook", ["notifications", "feishu", "webhook"]],
  ["feishuSign", ["notifications", "feishu", "sign_secret"]],
  ["librenmsToken", ["integrations", "librenms", "token"]],
  ["unpollerPassword", ["integrations", "unpoller", "password"]],
];

export function secretSet(body: Obj, path: Path): boolean {
  const v = getAt(body, path) as { $secret?: { set?: boolean; value?: string } } | undefined;
  return !!(v && typeof v === "object" && v.$secret && (v.$secret.set || v.$secret.value));
}

export function CredentialsForm({ body }: { body: Obj }) {
  const { t } = useTranslation();
  return (
    <Section title={t("config.mod.credentials")} note={t("config.form.credentialsNote")} testId="form-credentials">
      <ul className="space-y-1 text-xs sm:col-span-2">
        {SECRET_PATHS.map(([id, path]) => (
          <li key={id} className="flex items-center justify-between gap-2 border-b border-bg-3 py-1" data-testid={`secret-${id}`} data-set={secretSet(body, path)}>
            <span className="text-slate-300">{t(`config.form.secret.${id}` as "config.form.secret.dhcpPassword")}</span>
            <span className={secretSet(body, path) ? "text-state-normal" : "text-slate-500"}>{secretSet(body, path) ? t("config.secretSet") : t("config.secretUnset")}</span>
          </li>
        ))}
      </ul>
      <p className="text-[11px] text-slate-500 sm:col-span-2">{t("config.form.accessNote")}</p>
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
  "ping",
  "players",
  "layout",
  "dhcp",
  "feishu",
  "credentials",
  "identity",
  "import",
  "history",
  "json",
] as const;
export type Module = (typeof MODULES)[number];

// The module each pre-flight check belongs to (VB-10: a failed check says
// where to fix it).
export const CHECK_MODULE: Record<string, Module> = {
  basics: "basics",
  infra: "isp",
  collection: "switches",
  monitor: "ping",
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
  { id: "switches", module: "switches", done: (b) => arr(getAt(b, ["collection", "targets"])).length > 0 || !!getAt(b, ["collection", "discovery", "ranges"]) },
  { id: "vlan", module: "vlan", done: (b) => getAt(b, ["business_vlan", "enabled"]) === false || arr(getAt(b, ["infra", "business_vlans"])).length > 0 },
  { id: "players", module: "players", done: (b) => getAt(b, ["monitor", "players", "enabled"]) === true },
  { id: "dhcp", module: "dhcp", done: (b) => !!str(getAt(b, ["diagnostics", "dhcp", "kind"])) },
  { id: "preflight", done: () => false },
  { id: "apply", done: () => false },
  { id: "monitor", done: () => false },
];
