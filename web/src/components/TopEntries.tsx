import { useTranslation } from "react-i18next";
import { Bell, BellOff } from "lucide-react";
import { useAlerts } from "@/live/alerts";
import { useDeliveryError, useFeishuFailure } from "@/components/FeishuSending";
import { cn } from "@/lib/utils";

const btn = "inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded border px-2 text-sm";
const quiet = "border-transparent text-slate-300 hover:bg-bg-2";
// The server lists open events first and at most this many (useAlerts).
const LISTED = 50;

// Open alerts on every page: red with the count while something is wrong,
// a plain entry otherwise, and marked while the cards do not reach Feishu. A failed read shows no count (never "0").
export function AlertsEntry({ ws, onOpen }: { ws?: string; onOpen: () => void }) {
  const { t } = useTranslation();
  const q = useAlerts(ws);
  const open = q.error ? undefined : q.data?.events.filter((e) => !e.resolved_at).length;
  const failure = useFeishuFailure(ws);
  const word = useDeliveryError();
  const note = failure === null ? undefined : `${t("alerts.refusedShort")} · ${word(failure)}`;
  return (
    <button type="button" onClick={onOpen} title={note} data-testid="top-alerts" data-open={open ?? ""} className={cn(btn, open ? "border-state-alarm bg-state-alarm font-semibold text-white" : quiet)}>
      {note ? <BellOff className={cn("h-4 w-4", open ? "" : "text-state-critical")} aria-label={note} data-testid="top-feishu-failed" /> : <Bell className="h-3.5 w-3.5" aria-hidden />}
      {t("proto.nav.alerts")}
      {open ? <span className="tabular-nums">{open >= LISTED ? `${LISTED}+` : open}</span> : null}
    </button>
  );
}
