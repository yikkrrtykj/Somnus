import { useTranslation } from "react-i18next";
import { Send } from "lucide-react";
import { ErrorText } from "./ErrorText";
import { roleFor, useSession } from "@/lib/session";
import {
  useAlerts,
  useNotifyResume,
  useNotifyTest,
  type NotificationDelivery,
} from "@/live/alerts";
import { useLive } from "@/live/live";

export const deliveryTone: Record<NotificationDelivery["state"], string> = {
  sent: "text-state-normal",
  pending: "text-state-degraded",
  sending: "text-state-degraded",
  failed: "text-state-critical",
  uncertain: "text-state-degraded",
  suppressed_disabled: "text-slate-400",
  suppressed_lifecycle: "text-slate-400",
  suppressed_target_changed: "text-slate-400",
  suppressed_muted: "text-slate-400",
};

// useDeliveryError words the error code of a delivery.
export function useDeliveryError() {
  const { t, i18n } = useTranslation();
  return (c: string | null) => {
    if (!c) return "";
    const k = `alerts.error.${c}`;
    if (i18n.exists(k)) return t(k as "alerts.error.timeout");
    // Feishu answered with an HTTP status (http_429, http_502 …).
    const http = /^http_(\d{3})$/.exec(c);
    return http ? t("alerts.error.http", { status: http[1] ?? "" }) : c;
  };
}

// useFeishuFailure is the error code of the last card when it did not arrive
// (System Health, component feishu).
export function useFeishuFailure(ws?: string): string | null {
  const health = useLive(ws).snap?.domains.system_health?.body as { component_states?: Record<string, { state: string; reason?: string }> } | undefined;
  const c = health?.component_states?.feishu;
  return c?.state === "down" ? (c.reason ?? "").replace(/^feishu_failed:/, "") : null;
}

function useCanWrite(ws?: string) {
  const role = roleFor(useSession().data, ws);
  return role === "admin" || role === "operator";
}

// FeishuNotice says when the server sends nothing whatever the page says:
// its own stop switch, or restored data nobody confirmed; and when Feishu
// refuses what is sent.
export function FeishuNotice({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  // It lets every event of this server send again: an admin's to say.
  const admin = roleFor(useSession().data, ws) === "admin";
  const sending = useAlerts(ws).data?.status.sending;
  const resume = useNotifyResume(ws);
  const failure = useFeishuFailure(ws);
  const word = useDeliveryError();
  if (!sending || sending === "on")
    return failure === null ? null : (
      <p role="alert" className="rounded border border-state-critical/40 bg-state-critical/10 px-2 py-1 text-state-critical" data-testid="feishu-failed" data-code={failure}>
        {t("alerts.refused", { reason: word(failure) })}
      </p>
    );
  return (
    <div
      className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded border border-state-degraded/40 bg-state-degraded/10 px-2 py-1 text-state-degraded"
      data-testid={`alerts-${sending}`}
    >
      <span>{t(`alerts.${sending}`)}</span>
      {sending === "held" && admin ? (
        <button
          type="button"
          className="rounded border border-bg-3 bg-bg-2 px-2 py-0.5 text-slate-200 hover:bg-bg-3 disabled:opacity-50"
          data-testid="notify-resume"
          disabled={resume.isPending}
          onClick={() => resume.mutate()}
        >
          {t("alerts.resume")}
        </button>
      ) : null}
      <ErrorText error={resume.error} />
    </div>
  );
}

// FeishuTest sends one test card with the applied settings.
export function FeishuTest({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const canWrite = useCanWrite(ws);
  const word = useDeliveryError();
  const test = useNotifyTest(ws);
  if (!canWrite) return null;
  return (
    <span className="flex flex-wrap items-center gap-2 text-xs">
      <button
        type="button"
        className="inline-flex h-7 items-center gap-1 rounded border border-bg-3 bg-bg-2 px-2 text-xs text-slate-200 hover:bg-bg-3 disabled:opacity-50"
        data-testid="notify-test"
        disabled={test.isPending || !ws}
        onClick={() => test.mutate()}
      >
        <Send className="h-3.5 w-3.5" aria-hidden />
        {t("alerts.test")}
      </button>
      {test.data ? (
        <span
          data-testid="notify-test-result"
          data-state={test.data.state}
          className={deliveryTone[test.data.state]}
        >
          {t(`alerts.delivery.${test.data.state}`)}
          {test.data.last_error ? ` · ${word(test.data.last_error)}` : ""}
        </span>
      ) : null}
      <ErrorText error={test.error} />
    </span>
  );
}
