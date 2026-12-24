import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Pencil, Trash2 } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { api } from "@/lib/api";
import { roleFor, useSession } from "@/lib/session";
import { cn } from "@/lib/utils";
import { isAddress } from "@/pages/devices";
import { dash } from "@/live/infra";

// Devices added on the Ping page itself (V1 custom Ping): a name with an
// address or a domain name, probed as soon as it is saved. They are not
// part of the configuration.

export interface CustomRow {
  id: string;
  name: string;
  kind: string;
  address: string;
  // How it is asked: icmp, tcp (port), http or https (port, path).
  probe?: string;
  port?: number;
  path?: string;
  enabled: boolean;
  // Shown on the infrastructure screen; one at most.
  wall?: boolean;
  revision: number;
  private_cidrs?: string[] | null;
  dns_status?: string;
  dns_error?: string;
  // The probing target (absent: not probed now).
  key?: string;
}

type Mode = "icmp" | "tcp" | "http";
const modeOf = (r?: CustomRow): Mode => (r?.probe === "tcp" ? "tcp" : r?.probe === "http" || r?.probe === "https" ? "http" : "icmp");
export const isService = (r?: CustomRow) => modeOf(r) !== "icmp";

const urlOf = (r: CustomRow, host = r.address) => `${r.probe}://${host}${r.port === (r.probe === "https" ? 443 : 80) ? "" : `:${r.port}`}${r.path === "/" ? "" : (r.path ?? "")}`;

// What is asked, as it is written: an address, "10.0.0.5 TCP 1935" or a URL.
export const askedOf = (r: CustomRow) => {
  const at = dash(r.address);
  return modeOf(r) === "http" ? urlOf(r, at) : modeOf(r) === "tcp" ? `${at} TCP ${r.port}` : at;
};

// readURL takes a web address apart; http when it names no scheme. The path
// is shown to everybody, so an address with a query is refused.
export function readURL(text: string): { host: string; check: { probe: "http" | "https"; port: number; path: string } } | null {
  try {
    const u = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? text : `http://${text}`);
    if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.hostname || u.username || u.password || u.search || u.hash) return null;
    const probe = u.protocol === "https:" ? "https" : "http";
    return { host: u.hostname, check: { probe, port: Number(u.port) || (probe === "https" ? 443 : 80), path: u.pathname || "/" } };
  } catch {
    return null;
  }
}

// Every private range (the server accepts no other).
const PRIVATE = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"];

export function useCanAdd(ws: string | undefined): boolean {
  const s = useSession();
  const r = roleFor(s.data, ws);
  return r === "admin" || r === "operator";
}

export function CustomForm({ ws, row: opened, onClose }: { ws: string; row?: CustomRow; onClose: () => void }) {
  const { t } = useTranslation();
  // What the form was opened with: a change somebody else makes meanwhile is
  // a conflict, not silently overwritten with what was typed here.
  const [row] = useState(opened);
  // An answer that comes after the form was left closes no other form.
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const [name, setName] = useState(row?.name ?? "");
  const [mode, setMode] = useState<Mode>(modeOf(row));
  const [address, setAddress] = useState(row ? (modeOf(row) === "http" ? urlOf(row) : row.address) : "");
  const [port, setPort] = useState(modeOf(row) === "tcp" ? String(row?.port ?? "") : "");
  const [inside, setInside] = useState(!!row?.private_cidrs?.length);
  const [wall, setWall] = useState(!!row?.wall);
  const [busy, setBusy] = useState(false);
  const [asked, setAsked] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/ping/custom`;
  const send = async (f: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    try {
      await f();
      if (alive.current) onClose();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  };
  // What would be asked; null while it is not complete.
  const typed = address.trim();
  const target = mode === "http" ? (typed ? readURL(typed) : null) : mode === "tcp" ? (typed && /^\d{1,5}$/.test(port) && Number(port) >= 1 && Number(port) <= 65535 ? { host: typed, check: { probe: "tcp", port: Number(port), path: "" } } : null) : typed ? { host: typed, check: { probe: "icmp", port: 0, path: "" } } : null;
  const save = (e: FormEvent) => {
    e.preventDefault();
    const n = name.trim();
    if (!target) return;
    const { host: a, check } = target;
    const dns = !isAddress(a);
    // A domain name may only lead to an internal address when that was ticked.
    const endpoint = { kind: dns ? "dns" : "ipv4", address: a, check, ...(dns ? { private_cidrs: inside ? PRIVATE : [] } : {}) };
    const same = a === row?.address && check.probe === (row?.probe ?? "icmp") && check.port === (row?.port ?? 0) && check.path === (row?.path ?? "") && (!dns || inside === !!row?.private_cidrs?.length);
    void send(() =>
      row
        ? // A new address starts a new curve, so it is sent only when it changed.
          api("PATCH", `${base}/${row.id}`, { expected_revision: row.revision, change: { name: n, enabled: true, ...(wall === !!row.wall ? {} : { wall }), ...(same ? {} : endpoint) } })
        : api("POST", base, { name: n, group: "Other", ...endpoint, ...(wall ? { wall } : {}) }),
    );
  };
  const input = "h-9 w-full min-w-0 rounded border border-bg-3 bg-bg-0 px-2 text-sm text-slate-100 disabled:opacity-60";
  const btn = "inline-flex h-9 items-center gap-1 whitespace-nowrap rounded border border-bg-3 px-3 text-sm text-slate-200 hover:bg-bg-2 disabled:opacity-50";
  return (
    <form className="border-y border-bg-3 py-3" onSubmit={save} data-testid="ping-custom-form" data-mode={row ? "edit" : "add"}>
      <div className="flex flex-wrap items-end gap-2">
        <label className="w-full sm:w-56">
          <span className="block pb-1 text-xs text-slate-400">{t("proto.ping.add.name")}</span>
          <input className={input} value={name} disabled={busy} autoFocus maxLength={80} onChange={(e) => setName(e.target.value)} data-testid="ping-custom-name" />
        </label>
        <label className="w-full sm:w-32">
          <span className="block pb-1 text-xs text-slate-400">{t("proto.ping.add.check")}</span>
          <select className={input} value={mode} disabled={busy} onChange={(e) => setMode(e.target.value as Mode)} data-testid="ping-custom-check">
            {(["icmp", "tcp", "http"] as const).map((m) => (
              <option key={m} value={m}>
                {t(`proto.ping.add.mode.${m}`)}
              </option>
            ))}
          </select>
        </label>
        <label className="w-full sm:w-64">
          <span className="block pb-1 text-xs text-slate-400">{t(mode === "http" ? "proto.ping.add.url" : "proto.ping.add.address")}</span>
          <input className={input} value={address} disabled={busy} maxLength={253} spellCheck={false} autoCapitalize="none" onChange={(e) => setAddress(e.target.value)} data-testid="ping-custom-address" />
        </label>
        {mode === "tcp" ? (
          <label className="w-full sm:w-24">
            <span className="block pb-1 text-xs text-slate-400">{t("proto.ping.add.port")}</span>
            <input className={input} value={port} disabled={busy} maxLength={5} inputMode="numeric" onChange={(e) => setPort(e.target.value.trim())} data-testid="ping-custom-port" />
          </label>
        ) : null}
        <button type="submit" className="inline-flex h-9 items-center rounded bg-sky-600 px-4 text-sm font-medium text-white hover:bg-sky-500 disabled:opacity-50" disabled={busy || !name.trim() || !target} data-testid="ping-custom-save">
          {t(row && !row.enabled ? "proto.ping.add.enable" : "proto.ping.add.save")}
        </button>
        <button type="button" className={btn} disabled={busy} onClick={onClose} data-testid="ping-custom-cancel">
          {t("proto.ping.add.cancel")}
        </button>
        {row ? (
          <button
            type="button"
            className={cn(btn, "ml-auto", asked ? "border-state-critical text-state-critical" : "")}
            disabled={busy}
            onClick={() => (asked ? void send(() => api("DELETE", `${base}/${row.id}?expected_revision=${row.revision}`)) : setAsked(true))}
            data-testid="ping-custom-delete"
          >
            <Trash2 size={14} aria-hidden />
            {t(asked ? "proto.ping.add.deleteSure" : "proto.ping.add.delete")}
          </button>
        ) : null}
      </div>
      {mode === "http" && typed && !target ? <p className="mt-2 text-xs text-state-degraded">{t("proto.ping.add.badUrl")}</p> : null}
      {target && !isAddress(target.host) ? (
        <label className="mt-2 flex w-fit cursor-pointer items-center gap-2 text-xs text-slate-300">
          <input type="checkbox" checked={inside} disabled={busy} onChange={(e) => setInside(e.target.checked)} data-testid="ping-custom-inside" />
          {t("proto.ping.add.inside")}
        </label>
      ) : null}
      <label className="mt-2 flex w-fit cursor-pointer items-center gap-2 text-xs text-slate-300">
        <input type="checkbox" checked={wall} disabled={busy} onChange={(e) => setWall(e.target.checked)} data-testid="ping-custom-wall" />
        {t("proto.ping.add.wall")}
      </label>
      {error ? (
        <div className="pt-2">
          <ErrorText error={error} />
        </div>
      ) : null}
    </form>
  );
}

// corner: in the top right corner of its card.
export function EditButton({ row, onEdit, corner }: { row: CustomRow; onEdit: (id: string) => void; corner?: boolean }) {
  const { t } = useTranslation();
  return (
    <button
      type="button"
      className={cn("flex h-8 w-8 items-center justify-center rounded text-slate-400 hover:bg-bg-3 hover:text-slate-100", corner ? "absolute right-1 top-1" : "")}
      onClick={() => onEdit(row.id)}
      aria-label={t("proto.ping.add.edit", { name: row.name, interpolation: { escapeValue: false } })}
      title={t("proto.ping.add.edit", { name: row.name, interpolation: { escapeValue: false } })}
      data-testid={`ping-custom-edit-${row.id}`}
    >
      <Pencil size={14} aria-hidden />
    </button>
  );
}

// Why a device that was added is not probed now.
export function useIdleReason() {
  const { t, i18n } = useTranslation();
  return (r: CustomRow): string => {
    if (!r.enabled) return t("proto.ping.add.off");
    const known = (k: string) => (i18n.exists(k) ? t(k as "proto.ping.dnsStatus.DNS_OK") : "");
    return known(`proto.ping.dnsError.${r.dns_error ?? ""}`) || known(`proto.ping.dnsStatus.${r.dns_status ?? ""}`) || t("proto.ping.add.waiting");
  };
}

// A device that is not probed has no reading and no curve: its card says why.
export function IdleCard({ row, onEdit }: { row: CustomRow; onEdit?: (id: string) => void }) {
  const reason = useIdleReason();
  return (
    <div className="relative min-w-0 border border-transparent border-t-bg-3 p-2" data-testid={`ping-custom-idle-${row.id}`}>
      <div className={cn("truncate text-sm font-semibold text-slate-100", onEdit ? "pr-8" : "")}>{row.name}</div>
      <div className="truncate text-xs tabular-nums text-slate-500">{askedOf(row)}</div>
      <p className="mt-1 text-sm text-slate-400">{reason(row)}</p>
      {onEdit ? <EditButton row={row} onEdit={onEdit} corner /> : null}
    </div>
  );
}
