import { createContext, useContext, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { NumberBox } from "@/components/NumberBox";
import { cn } from "@/lib/utils";
import { getAt, setAt, str, type Obj, type Path } from "./json";
import type { SecretId, Secrets, Watched } from "./configModel";
import { secretSet } from "./configModel";

// The parts of the configuration pages. A box edits the body that is held
// by the page (Config.tsx); nothing here writes to the server.

export interface Form {
  ws: string;
  body: Obj;
  // The configuration that runs now.
  applied: Obj;
  set: (next: Obj) => void;
  patch: (path: Path, value: unknown) => void;
  secrets: Secrets;
  setSecret: (id: SecretId, value: string) => void;
  // What is wrong with a box, by its id; empty until a save was tried.
  bad: ReadonlyMap<string, string>;
  found: Discovery | undefined;
  // The revision that runs now, and "save and apply" from inside a page.
  revision: number;
  save: () => void;
  saving: boolean;
}

export interface Discovery {
  enabled: boolean;
  addresses: number;
  last_sweep_at?: string;
  switches: (Watched & { role: "access" | "stage"; answering: boolean })[];
  unconfirmed: Watched[];
}

export const FormContext = createContext<Form | null>(null);
export function useForm(): Form {
  const f = useContext(FormContext);
  if (!f) throw new Error("no form");
  return f;
}

const box = "h-8 w-full min-w-0 rounded border bg-bg-0 px-2 text-sm text-slate-100 placeholder:text-slate-500";
const edge = (bad: boolean) => (bad ? "border-state-critical" : "border-bg-3");

// One part of a page: its name on the left, its boxes on the right.
export function Sec({ title, note, children, testId }: { title: string; note?: ReactNode; children: ReactNode; testId?: string }) {
  return (
    <section className="grid gap-x-8 gap-y-2 border-t border-bg-3 py-4 sm:grid-cols-[13rem_minmax(0,1fr)]" data-testid={testId}>
      <div>
        <h3 className="text-sm font-semibold text-slate-100">{title}</h3>
        {note ? <p className="pt-1 text-xs leading-snug text-slate-400">{note}</p> : null}
      </div>
      <div className="min-w-0 space-y-3">{children}</div>
    </section>
  );
}

export const Row = ({ children }: { children: ReactNode }) => <div className="flex flex-wrap items-start gap-3">{children}</div>;

export function Bad({ id }: { id: string }) {
  const text = useForm().bad.get(id);
  return text ? (
    <span className="block pt-1 text-xs text-state-critical" data-testid={`bad-${id}`}>
      {text}
    </span>
  ) : null;
}

// Field: a box with its name above it. w: its width on a computer; half: two
// of them share a line on a phone.
export function Field({ id, label, w = "sm:w-44", half, children }: { id: string; label: string; w?: string; half?: boolean; children: ReactNode }) {
  return (
    <label id={`f-${id}`} className={cn("block min-w-0 scroll-mb-24 scroll-mt-24", half ? "w-[calc(50%-0.375rem)]" : "w-full", w)}>
      <span className="block truncate pb-1 text-xs text-slate-400">{label}</span>
      {children}
      <Bad id={id} />
    </label>
  );
}

interface InputProps {
  id: string;
  value: string;
  onChange: (v: string) => void;
  type?: "text" | "password";
  // The smallest and largest number of a box that takes a whole number.
  range?: [number, number];
  placeholder?: string;
  label?: string;
  disabled?: boolean;
  testId?: string;
}

export function Box({ id, value, onChange, type = "text", range, placeholder, label, disabled, testId }: InputProps) {
  const { bad } = useForm();
  if (range)
    return (
      <NumberBox
        className={cn(box, edge(bad.has(id)), "tabular-nums disabled:opacity-60")}
        value={value}
        onChange={onChange}
        range={range}
        quiet={bad.has(id)}
        placeholder={placeholder}
        disabled={disabled}
        aria-label={label}
        aria-invalid={bad.has(id)}
        data-testid={testId ?? `cfg-${id}`}
      />
    );
  return (
    <input
      className={cn(box, edge(bad.has(id)), "disabled:opacity-60")}
      type={type}
      autoComplete={type === "password" ? "new-password" : "off"}
      spellCheck={false}
      value={value}
      placeholder={placeholder}
      disabled={disabled}
      aria-label={label}
      aria-invalid={bad.has(id)}
      onChange={(e) => onChange(e.target.value)}
      data-testid={testId ?? `cfg-${id}`}
    />
  );
}

export function Pick({ id, value, onChange, options, label, testId }: { id: string; value: string; onChange: (v: string) => void; options: [string, string][]; label?: string; testId?: string }) {
  const { bad } = useForm();
  return (
    <select className={cn(box, edge(bad.has(id)))} value={value} aria-label={label} onChange={(e) => onChange(e.target.value)} data-testid={testId ?? `cfg-${id}`}>
      {options.map(([v, l]) => (
        <option key={v} value={v}>
          {l}
        </option>
      ))}
    </select>
  );
}

export function Check({ id, checked, onChange, children }: { id: string; checked: boolean; onChange: (v: boolean) => void; children: ReactNode }) {
  return (
    <label id={`f-${id}`} className="flex w-fit items-start gap-2 text-sm text-slate-200">
      <input type="checkbox" className="mt-0.5 h-4 w-4 shrink-0" checked={checked} onChange={(e) => onChange(e.target.checked)} data-testid={`cfg-${id}`} />
      <span>{children}</span>
    </label>
  );
}

// ---- Boxes bound to a path of the body -------------------------------------

export function TextAt({ id, path, label, w, half, placeholder, range }: { id: string; path: Path; label: string; w?: string; half?: boolean; placeholder?: string; range?: [number, number] }) {
  const { body, patch } = useForm();
  return (
    <Field id={id} label={label} w={w} half={half}>
      <Box id={id} range={range} value={range?.[0] && getAt(body, path) === 0 ? "" : str(getAt(body, path))} placeholder={placeholder} onChange={(v) => patch(path, v === "" ? undefined : range ? Number(v) : v)} />
    </Field>
  );
}

export function PickAt({ id, path, label, w, half, options, fallback = "" }: { id: string; path: Path; label: string; w?: string; half?: boolean; options: [string, string][]; fallback?: string }) {
  const { body, patch } = useForm();
  return (
    <Field id={id} label={label} w={w} half={half}>
      <Pick id={id} value={str(getAt(body, path)) || fallback} options={options} onChange={(v) => patch(path, v || undefined)} />
    </Field>
  );
}

export function CheckAt({ id, path, children }: { id: string; path: Path; children: ReactNode }) {
  const { body, patch } = useForm();
  return (
    <Check id={id} checked={getAt(body, path) === true} onChange={(v) => patch(path, v)}>
      {children}
    </Check>
  );
}

// ListAt: a list of words on one line, or one per line; names may hold
// spaces and are parted by commas alone. The text stays as it
// is typed until the box is left.
export function ListAt({ id, path, label, placeholder, w, lines, names }: { id: string; path: Path; label: string; placeholder?: string; w?: string; lines?: number; names?: boolean }) {
  const { body, patch, bad } = useForm();
  const [typed, setTyped] = useState<string | null>(null);
  const v = getAt(body, path);
  const saved = Array.isArray(v) ? v.map(str).join(lines ? "\n" : ", ") : "";
  const change = (text: string) => {
    setTyped(text);
    const xs = text
      .split(lines ? "\n" : names ? /[,;\uff0c\u3001\uff1b]+/ : /[\s,;\uff0c\u3001\uff1b]+/)
      .map((x) => x.trim())
      .filter(Boolean);
    patch(path, xs.length ? xs : undefined);
  };
  const shared = { value: typed ?? saved, placeholder, spellCheck: false, onBlur: () => setTyped(null), "aria-invalid": bad.has(id), "data-testid": `cfg-${id}` };
  return (
    <Field id={id} label={label} w={w}>
      {lines ? (
        <textarea className={cn(box, edge(bad.has(id)), "h-auto py-1 tabular-nums")} rows={lines} onChange={(e) => change(e.target.value)} {...shared} />
      ) : (
        <input className={cn(box, edge(bad.has(id)))} onChange={(e) => change(e.target.value)} {...shared} />
      )}
    </Field>
  );
}

// SecretBox: a password is only ever typed; an empty box keeps the one there
// is.
export function SecretBox({ id, name, unset }: { id: string; name: SecretId; unset?: string }) {
  const { t } = useTranslation();
  const { body, secrets, setSecret } = useForm();
  const set = secretSet(body, name);
  return <Box id={id} type="password" value={secrets[name] ?? ""} placeholder={set ? t("config.keep") : unset} onChange={(v) => setSecret(name, v)} testId={`cfg-${id}`} />;
}

export function Fold({ title, children, open, testId }: { title: string; children: ReactNode; open?: boolean; testId?: string }) {
  return (
    <details open={open || undefined} data-testid={testId}>
      <summary className="w-fit cursor-pointer text-sm text-slate-300">{title}</summary>
      <div className="space-y-3 pt-3">{children}</div>
    </details>
  );
}

export const button = "inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded border border-bg-3 px-3 text-sm text-slate-200 hover:bg-bg-2 disabled:opacity-50";

// ---- Lists -----------------------------------------------------------------

export interface Column {
  key: string;
  label: string;
  // The width on a computer.
  w: string;
  // A column of whole numbers in this range.
  range?: [number, number];
  options?: [string, string][];
  placeholder?: string;
  cell?: (row: Obj, i: number) => ReactNode;
}

// Rows: a short list, one line per entry; on a phone the boxes of an entry
// are in two columns. The id of a box is <id>.<line>.<key>.
export function Rows({ id, rows, onChange, columns, add, fresh, movable, rowKey = (_, i) => i }: { rowKey?: (row: Obj, i: number) => string | number; id: string; rows: Obj[]; onChange: (rows: Obj[]) => void; columns: Column[]; add?: string; fresh?: () => Obj; movable?: boolean }) {
  const { t } = useTranslation();
  const edit = (i: number, c: Column, v: string) => onChange(rows.map((r, j) => (j === i ? (setAt(r, [c.key], v === "" ? undefined : c.range ? Number(v) : v) as Obj) : r)));
  const move = (i: number, by: number) => {
    const next = [...rows];
    [next[i], next[i + by]] = [next[i + by] as Obj, next[i] as Obj];
    onChange(next);
  };
  const icon = "rounded p-1.5 text-slate-400 hover:bg-bg-2 hover:text-slate-200 disabled:opacity-30";
  return (
    <div data-testid={`cfg-${id}`} data-rows={rows.length}>
      {rows.length ? (
        <div className="hidden gap-2 pb-1 text-xs text-slate-400 sm:flex">
          {columns.map((c) => (
            <span key={c.key} className={cn("shrink-0 truncate", c.w)}>
              {c.label}
            </span>
          ))}
        </div>
      ) : null}
      {rows.map((r, i) => (
        <div key={rowKey(r, i)} className="mb-2 grid grid-cols-2 items-start gap-2 max-sm:border-b max-sm:border-bg-3 max-sm:pb-3 sm:flex" data-testid={`cfg-${id}.${i}`}>
          {columns.map((c) => {
            const at = `${id}.${i}.${c.key}`;
            return (
              <label key={c.key} id={`f-${at}`} className={cn("block min-w-0 shrink-0 scroll-mt-24", c.w)}>
                <span className="block pb-1 text-xs text-slate-400 sm:hidden">{c.label}</span>
                {c.cell ? (
                  c.cell(r, i)
                ) : c.options ? (
                  <Pick id={at} label={c.label} value={str(r[c.key])} options={c.options} onChange={(v) => edit(i, c, v)} />
                ) : (
                  <Box id={at} label={c.label} range={c.range} value={str(r[c.key])} placeholder={c.placeholder} onChange={(v) => edit(i, c, v)} />
                )}
                <Bad id={at} />
              </label>
            );
          })}
          <span className="flex self-end whitespace-nowrap max-sm:justify-end max-sm:[grid-column-end:-1] sm:self-start">
            {movable ? (
              <>
                <button type="button" className={icon} disabled={i === 0} onClick={() => move(i, -1)} aria-label={t("config.moveUp")} title={t("config.moveUp")} data-testid={`cfg-${id}.${i}.up`}>
                  <ArrowUp className="h-4 w-4" aria-hidden />
                </button>
                <button type="button" className={icon} disabled={i === rows.length - 1} onClick={() => move(i, 1)} aria-label={t("config.moveDown")} title={t("config.moveDown")} data-testid={`cfg-${id}.${i}.down`}>
                  <ArrowDown className="h-4 w-4" aria-hidden />
                </button>
              </>
            ) : null}
            {add ? (
              <button type="button" className={cn(icon, "hover:text-state-critical")} onClick={() => onChange(rows.filter((_, j) => j !== i))} aria-label={t("config.remove")} title={t("config.remove")} data-testid={`cfg-${id}.${i}.remove`}>
                <Trash2 className="h-4 w-4" aria-hidden />
              </button>
            ) : null}
          </span>
        </div>
      ))}
      {add && fresh ? (
        <button type="button" className={button} onClick={() => onChange([...rows, fresh()])} data-testid={`cfg-${id}.add`}>
          <Plus className="h-4 w-4" aria-hidden />
          {add}
        </button>
      ) : null}
    </div>
  );
}
