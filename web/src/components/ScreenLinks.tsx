import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { api } from "@/lib/api";
import { KIOSK_SCREENS, type KioskScreen } from "@/lib/kiosk";
import { SCREEN_LABEL } from "@/pages/Kiosk";
import { fmtStampDateTime } from "@/proto/format";

export interface ScreenLink {
  id: string;
  code: string;
  name: string;
  screens: KioskScreen[];
  expires_at: string;
  last_seen_at: string | null;
}

const DAYS = [7, 30, 90] as const;

// The clipboard API exists on https and localhost only; a console opened by
// the server's IP address copies through a selection.
async function copyText(text: string): Promise<boolean> {
  try {
    if (window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    /* fall through to the selection */
  }
  const box = document.createElement("textarea");
  box.value = text;
  box.setAttribute("readonly", "");
  box.style.position = "fixed";
  box.style.opacity = "0";
  // Inside the dialog: it keeps the focus to itself.
  (document.querySelector("[role=dialog]") ?? document.body).appendChild(box);
  box.select();
  try {
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    box.remove();
  }
}

// One address: large, because it is read off this page and typed elsewhere.
function LinkRow({ link, asked, busy, onRevoke }: { link: ScreenLink; asked: boolean; busy: boolean; onRevoke: () => void }) {
  const { t, i18n } = useTranslation();
  const [copied, setCopied] = useState(false);
  const address = `${window.location.host}/s/${link.code}`;
  const screens = link.screens.map((s) => t(SCREEN_LABEL[s])).join(" · ");
  return (
    <li className="space-y-1 py-3" data-testid={`screen-links-${link.id}`}>
      <div className="flex items-baseline gap-2">
        <span className="min-w-0 truncate text-slate-200">{link.name || screens}</span>
        {link.name ? <span className="shrink-0 text-xs text-slate-400">{screens}</span> : null}
      </div>
      {link.code ? (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span className="select-all break-all text-2xl font-semibold tabular-nums text-slate-50" data-testid="screen-links-address">
            {address}
          </span>
          <Button size="sm" variant="outline" onClick={() => void copyText(`${window.location.protocol}//${address}`).then(setCopied)} data-testid="screen-links-copy">
            {copied ? <Check className="h-3.5 w-3.5" aria-hidden /> : <Copy className="h-3.5 w-3.5" aria-hidden />}
            {t(copied ? "screenLinks.copied" : "screenLinks.copy")}
          </Button>
        </div>
      ) : null}
      <div className="flex items-center justify-between gap-3 text-xs text-slate-400">
        <span>
          {t("screenLinks.until", { time: fmtStampDateTime(link.expires_at, i18n.language) })} · {link.last_seen_at ? t("screenLinks.seen", { time: fmtStampDateTime(link.last_seen_at, i18n.language) }) : t("screenLinks.unused")}
        </span>
        <Button size="sm" variant={asked ? "danger" : "outline"} disabled={busy} onClick={onRevoke} data-testid={`screen-links-revoke-${link.id}`}>
          {t(asked ? "screenLinks.revokeSure" : "screenLinks.revoke")}
        </Button>
      </div>
    </li>
  );
}

// ScreenLinks makes, lists and revokes the short addresses that open a big
// screen without a login.
export function ScreenLinks({ ws, open, onOpenChange }: { ws: string; open: boolean; onOpenChange: (o: boolean) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/kiosk-credentials`;
  const [name, setName] = useState("");
  const [screens, setScreens] = useState<readonly KioskScreen[]>(["tournament"]);
  const [days, setDays] = useState("30");
  const [asked, setAsked] = useState<string | null>(null);
  const list = useQuery({ queryKey: ["screen-links", ws], enabled: open, refetchInterval: 10_000, queryFn: ({ signal }) => api<ScreenLink[]>("GET", base, undefined, signal) });
  const refresh = () => qc.invalidateQueries({ queryKey: ["screen-links", ws] });
  const issue = useMutation({
    mutationFn: () => api("POST", base, { name: name.trim(), screens, ttl_seconds: Number(days) * 86_400 }),
    onSuccess: () => {
      setName("");
      return refresh();
    },
  });
  const revoke = useMutation({
    mutationFn: (id: string) => api("DELETE", `${base}/${encodeURIComponent(id)}`),
    onSuccess: () => {
      setAsked(null);
      return refresh();
    },
  });
  const close = (o: boolean) => {
    if (!o) {
      issue.reset();
      revoke.reset();
      setAsked(null);
    }
    onOpenChange(o);
  };
  const loopback = /^(localhost|127\.|\[::1\])/.test(window.location.hostname);
  return (
    <Dialog open={open} onOpenChange={close} title={t("screenLinks.title")} closeLabel={t("common.close")}>
      <div className="max-h-[75vh] space-y-4 overflow-y-auto text-sm" data-testid="screen-links">
        <p className="text-xs leading-snug text-slate-400">{t("screenLinks.hint")}</p>
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            issue.mutate();
          }}
        >
          <div className="flex flex-wrap gap-x-4 gap-y-1">
            {KIOSK_SCREENS.map((s) => (
              <label key={s} className="inline-flex items-center gap-1.5">
                <input type="checkbox" className="h-4 w-4 shrink-0" checked={screens.includes(s)} onChange={(e) => setScreens(KIOSK_SCREENS.filter((x) => (x === s ? e.target.checked : screens.includes(x))))} data-testid={`screen-links-pick-${s}`} />
                {t(SCREEN_LABEL[s])}
              </label>
            ))}
          </div>
          <div className="flex flex-wrap items-end gap-2">
            <label className="min-w-0 flex-1 space-y-1">
              <span className="block text-xs text-slate-400">{t("screenLinks.name")}</span>
              <Input value={name} maxLength={64} onChange={(e) => setName(e.target.value)} placeholder={t("screenLinks.nameExample")} data-testid="screen-links-name" />
            </label>
            <Select label={t("screenLinks.valid")} value={days} onValueChange={setDays} options={DAYS.map((d) => ({ value: String(d), label: t("screenLinks.days", { n: d }) }))} testId="screen-links-days" />
            <Button type="submit" disabled={issue.isPending || screens.length === 0} data-testid="screen-links-create">
              {t("screenLinks.create")}
            </Button>
          </div>
        </form>
        {loopback ? <p className="text-xs text-state-degraded">{t("screenLinks.loopback")}</p> : null}
        {issue.error ? <ErrorText error={issue.error} /> : null}
        {list.error ? <ErrorText error={list.error} /> : null}
        {revoke.error ? <ErrorText error={revoke.error} /> : null}
        <ul className="divide-y divide-bg-3 border-t border-bg-3" data-testid="screen-links-list">
          {list.data?.map((e) => (
            <LinkRow key={e.id} link={e} asked={asked === e.id} busy={revoke.isPending} onRevoke={() => (asked === e.id ? revoke.mutate(e.id) : setAsked(e.id))} />
          ))}
          {list.data?.length === 0 ? <li className="py-2 text-xs text-slate-400">{t("screenLinks.none")}</li> : null}
        </ul>
      </div>
    </Dialog>
  );
}
