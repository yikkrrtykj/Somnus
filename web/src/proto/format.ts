// Unit formatting (UI-DESIGN-SYSTEM 4): one scale per axis, explicit
// units, tabular numerals. null is shown as "—" (no sample), never 0.

const BIT_UNITS = ["bps", "Kbps", "Mbps", "Gbps", "Tbps"];

export function bitScale(max: number): { div: number; unit: string } {
  let i = 0;
  let div = 1;
  while (i < BIT_UNITS.length - 1 && max >= div * 1000) {
    div *= 1000;
    i++;
  }
  return { div, unit: BIT_UNITS[i] ?? "bps" };
}

export function fmtBps(v: number | null | undefined): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return "—";
  const { div, unit } = bitScale(Math.abs(v));
  const n = v / div;
  return `${n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2)} ${unit}`;
}

export function fmtMs(v: number | null | undefined): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return "—";
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ms`;
}

export function fmtPct(v: number | null | undefined, digits = 0): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return "—";
  return `${v.toFixed(digits)}%`;
}

export function fmtBytes(v: number | null | undefined): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return "—";
  const u = ["B", "KiB", "MiB", "GiB"];
  let i = 0;
  let n = v;
  while (n >= 1024 && i < u.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(1)} ${u[i]}`;
}

export function fmtTime(ts: number | null | undefined, lang: string): string {
  if (ts === null || ts === undefined) return "—";
  return new Date(ts * 1000).toLocaleTimeString(lang, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
}

// fmtDateTime takes Unix seconds (not milliseconds, as Date.parse returns);
// for an RFC 3339 string use fmtStampDateTime.
export function fmtDateTime(ts: number | null | undefined, lang: string): string {
  if (ts === null || ts === undefined || !Number.isFinite(ts)) return "—";
  return new Date(ts * 1000).toLocaleString(lang, { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
}

// fmtStampDateTime formats an RFC 3339 timestamp from the API; an empty or
// unparsable value is "—", never a made-up date.
export function fmtStampDateTime(s: string | null | undefined, lang: string): string {
  if (!s) return "—";
  const ms = Date.parse(s);
  return Number.isFinite(ms) ? fmtDateTime(Math.floor(ms / 1000), lang) : "—";
}

// Uptime: whole days and hours, minutes below one hour.
export function fmtDuration(sec: number | null | undefined, lang: string): string {
  if (sec === null || sec === undefined || !Number.isFinite(sec)) return "—";
  const zh = lang.startsWith("zh");
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return zh ? `${d}天${h ? `${h}小时` : ""}` : `${d}d${h ? ` ${h}h` : ""}`;
  if (h > 0) return zh ? `${h}小时${m ? `${m}分` : ""}` : `${h}h${m ? ` ${m}m` : ""}`;
  return zh ? `${m}分` : `${m}m`;
}

// VB-26: a duration in the unit that reads best (ms, s, min, h), never a
// raw millisecond count.
export function fmtAge(ms: number | null | undefined, lang: string): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "—";
  const zh = lang.startsWith("zh");
  if (ms < 1000) return fmtMs(ms);
  const s = ms / 1000;
  if (s < 60) return `${s.toFixed(s < 10 && s % 1 ? 1 : 0)} ${zh ? "秒" : "s"}`;
  if (s < 3600) {
    const m = Math.floor(s / 60);
    const r = Math.round(s % 60);
    return zh ? `${m} 分 ${r} 秒` : `${m}m ${r}s`;
  }
  return fmtDuration(s, lang);
}

// localInput writes Unix seconds the way <input type="datetime-local"> has it.
export function localInput(ts: number): string {
  const d = new Date(ts * 1000);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}
