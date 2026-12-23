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
import { KIOSK_SCREENS, kioskLink, type KioskScreen } from "@/lib/kiosk";
import { fmtStampDateTime } from "@/proto/format";

interface Entry {
  id: string;
  name: string;
  screens: KioskScreen[];
  expires_at: string;
  last_seen_at: string | null;
}
interface Issued {
  id: string;
  token: string;
  screens: KioskScreen[];
}

const DAYS = [7, 30, 90] as const;
const LABEL = { tournament: "proto.event.openTournament", infra: "proto.event.openInfra", ping: "proto.event.openPing" } as const;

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

function LinkLine({ screen, url }: { screen: KioskScreen; url: string }) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  return (
    <div className="flex items-center gap-2">
      <span className="w-24 shrink-0 text-xs text-slate-400">{t(LABEL[screen])}</span>
      <Input readOnly value={url} onFocus={(e) => e.currentTarget.select()} aria-label={t(LABEL[screen])} data-testid={`screen-link-${screen}`} className="min-w-0 flex-1 text-xs" />
      <Button size="sm" variant="outline" onClick={() => void copyText(url).then(setCopied)} data-testid={`screen-link-copy-${screen}`}>
        {copied ? <Check className="h-3.5 w-3.5" aria-hidden /> : <Copy className="h-3.5 w-3.5" aria-hidden />}
        {t(copied ? "screenLinks.copied" : "screenLinks.copy")}
      </Button>
    </div>
  );
}

// ScreenLinks makes, lists and revokes the links that open a big screen
// without a login. The server shows a link once, when it is made.
export function ScreenLinks({ ws, open, onOpenChange }: { ws: string; open: boolean; onOpenChange: (o: boolean) => void }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/kiosk-credentials`;
  const [name, setName] = useState("");
  const [screens, setScreens] = useState<readonly KioskScreen[]>(KIOSK_SCREENS);
  const [days, setDays] = useState("30");
  const [asked, setAsked] = useState<string | null>(null);
  const list = useQuery({ queryKey: ["screen-links", ws], enabled: open, refetchInterval: 10_000, queryFn: ({ signal }) => api<Entry[]>("GET", base, undefined, signal) });
  const refresh = () => qc.invalidateQueries({ queryKey: ["screen-links", ws] });
  const issue = useMutation({
    mutationFn: () => api<Issued>("POST", base, { name: name.trim(), screens, ttl_seconds: Number(days) * 86_400 }),
    onSuccess: () => {
      setName("");
      void refresh();
    },
  });
  const revoke = useMutation({
    mutationFn: (id: string) => api("DELETE", `${base}/${encodeURIComponent(id)}`),
    onSuccess: (_, id) => {
      setAsked(null);
      if (issue.data?.id === id) issue.reset();
      void refresh();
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
  const at = `${window.location.origin}${window.location.pathname}`;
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
                <input type="checkbox" checked={screens.includes(s)} onChange={(e) => setScreens(KIOSK_SCREENS.filter((x) => (x === s ? e.target.checked : screens.includes(x))))} data-testid={`screen-links-pick-${s}`} />
                {t(LABEL[s])}
              </label>
            ))}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Input value={name} maxLength={64} onChange={(e) => setName(e.target.value)} placeholder={t("screenLinks.name")} aria-label={t("screenLinks.name")} className="min-w-0 flex-1" data-testid="screen-links-name" />
            <Select label={t("screenLinks.valid")} value={days} onValueChange={setDays} options={DAYS.map((d) => ({ value: String(d), label: t("screenLinks.days", { n: d }) }))} testId="screen-links-days" />
            <Button type="submit" disabled={issue.isPending || screens.length === 0} data-testid="screen-links-create">
              {t("screenLinks.create")}
            </Button>
          </div>
        </form>
        {issue.error ? <ErrorText error={issue.error} /> : null}
        {issue.data ? (
          <div className="space-y-2 border border-bg-3 bg-bg-1 p-2" data-testid="screen-links-new">
            <p className="text-xs text-slate-300">{t("screenLinks.once")}</p>
            {issue.data.screens.map((s) => (
              <LinkLine key={`${issue.data.id}-${s}`} screen={s} url={kioskLink(at, issue.data.token, s)} />
            ))}
            {loopback ? <p className="text-xs text-state-degraded">{t("screenLinks.loopback")}</p> : null}
          </div>
        ) : null}
        {list.error ? <ErrorText error={list.error} /> : null}
        {revoke.error ? <ErrorText error={revoke.error} /> : null}
        <ul className="divide-y divide-bg-3 border-t border-bg-3" data-testid="screen-links-list">
          {list.data?.map((e) => (
            <li key={e.id} className="flex items-center gap-3 py-2" data-testid={`screen-links-${e.id}`}>
              <div className="min-w-0 flex-1">
                <div className="truncate">{e.name || e.screens.map((s) => t(LABEL[s])).join(" · ")}</div>
                <div className="text-xs text-slate-400">
                  {e.name ? `${e.screens.map((s) => t(LABEL[s])).join(" · ")} · ` : ""}
                  {t("screenLinks.until", { time: fmtStampDateTime(e.expires_at, i18n.language) })} · {e.last_seen_at ? t("screenLinks.seen", { time: fmtStampDateTime(e.last_seen_at, i18n.language) }) : t("screenLinks.unused")}
                </div>
              </div>
              <Button size="sm" variant={asked === e.id ? "danger" : "outline"} disabled={revoke.isPending} onClick={() => (asked === e.id ? revoke.mutate(e.id) : setAsked(e.id))} data-testid={`screen-links-revoke-${e.id}`}>
                {t(asked === e.id ? "screenLinks.revokeSure" : "screenLinks.revoke")}
              </Button>
            </li>
          ))}
          {list.data?.length === 0 ? <li className="py-2 text-xs text-slate-400">{t("screenLinks.none")}</li> : null}
        </ul>
      </div>
    </Dialog>
  );
}
