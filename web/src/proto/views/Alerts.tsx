import { useTranslation } from "react-i18next";
import { ErrorText } from "@/components/ErrorText";
import {
  deliveryTone,
  FeishuNotice,
  FeishuTest,
  useDeliveryError,
} from "@/components/FeishuSending";
import { useSignedIn } from "@/lib/session";
import { cn } from "@/lib/utils";
import {
  useAlerts,
  useDeliveries,
  type AlertEvent,
} from "@/live/alerts";
import { dash } from "@/live/infra";
import { fmtStampDateTime } from "../format";
import { Panel } from "../ui";

// V2.0-E E3: alert events (open first) and Feishu deliveries. A
// banner says when the server itself sends nothing.

const eventTone = (e: AlertEvent) =>
  e.resolved_at
    ? e.resolution === "withdrawn"
      ? "text-slate-400"
      : "text-state-normal"
    : e.phase === "recovering"
      ? "text-state-degraded"
      : "text-state-critical";

export function AlertsPanel({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const alerts = useAlerts(ws);
  const deliveries = useDeliveries(ws);
  const code = useDeliveryError();
  const signedIn = useSignedIn();
  const events = alerts.data?.events ?? [];
  const open = events.filter((e) => !e.resolved_at);
  return (
    <Panel
      testId="alerts-panel"
      title={t("alerts.title")}
      extra={<FeishuTest ws={ws} />}
    >
      <div className="space-y-2 text-xs">
        <FeishuNotice ws={ws} />
        <ErrorText error={alerts.error} />
        <div
          className="flex flex-wrap gap-3 text-slate-400"
          data-testid="alerts-summary"
          data-open={open.length}
        >
          <span>{t("alerts.open", { n: open.length })}</span>
          <span>{t("alerts.total", { n: events.length })}</span>
        </div>
        {alerts.data && events.length === 0 ? (
          <p className="text-slate-500" data-testid="alerts-empty">
            {t("alerts.none")}
          </p>
        ) : null}
        {events.length > 0 ? (
          <div className="max-h-64 overflow-auto">
            <table className="w-full text-left">
              <thead className="text-slate-500">
                <tr>
                  <th className="py-0.5 pr-2 font-normal">
                    {t("alerts.col.subject")}
                  </th>
                  <th className="pr-2 font-normal">
                    {t("alerts.col.category")}
                  </th>
                  <th className="pr-2 font-normal">{t("alerts.col.since")}</th>
                  <th className="font-normal">{t("alerts.col.state")}</th>
                </tr>
              </thead>
              <tbody>
                {events.map((e) => (
                  <tr
                    key={e.id}
                    className="border-t border-bg-3"
                    data-testid={`alert-${e.id}`}
                    data-category={e.category}
                    data-open={e.resolved_at ? "0" : "1"}
                  >
                    <td className="py-0.5 pr-2 text-slate-200">{dash(e.subject)}</td>
                    <td className="pr-2 text-slate-400">
                      {t(`alerts.category.${e.category}`)}
                    </td>
                    <td className="pr-2 font-mono text-xs text-slate-400" data-testid={`alert-${e.id}-since`}>
                      {fmtStampDateTime(e.problem_since, i18n.language)}
                    </td>
                    <td className={cn("whitespace-nowrap", eventTone(e))}>
                      {e.resolved_at
                        ? t(`alerts.resolution.${e.resolution ?? "recovered"}`)
                        : t(`alerts.phase.${e.phase || "firing"}`)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : null}
        {signedIn ? <div>
          <p className="mb-1 font-semibold text-slate-300">
            {t("alerts.deliveries")}
          </p>
          {deliveries.data?.deliveries.length === 0 ? (
            <p className="text-slate-500">{t("alerts.none")}</p>
          ) : null}
          <ul className="space-y-0.5">
            {(deliveries.data?.deliveries ?? []).map((d) => (
              <li
                key={d.id}
                className="flex flex-wrap gap-2"
                data-testid={`delivery-${d.id}`}
                data-state={d.state}
              >
                <span className="font-mono text-xs text-slate-500" data-testid={`delivery-${d.id}-time`}>
                  {fmtStampDateTime(d.created_at, i18n.language)}
                </span>
                <span className="text-slate-300">
                  {t(`alerts.kind.${d.kind}`)}
                </span>
                <span className={deliveryTone[d.state]}>
                  {t(`alerts.delivery.${d.state}`)}
                </span>
                {d.last_error ? (
                  <span className="text-slate-500">{code(d.last_error)}</span>
                ) : null}
              </li>
            ))}
          </ul>
        </div> : null}
      </div>
    </Panel>
  );
}
