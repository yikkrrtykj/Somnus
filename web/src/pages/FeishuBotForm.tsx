import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";

// The Feishu custom app that answers "@bot <event> <command>" in one group
// (V1 feishu_bridge). The app secret is write-only like the webhook: the
// draft only shows whether it is set; a typed value is sent once on save.

export interface DraftFeishuBot {
  enabled?: boolean;
  app_id?: string;
  app_secret?: { $secret?: { set?: boolean } };
  chat?: string;
  lark?: boolean;
  delete_apply?: boolean;
  delete_as?: string;
}

export function parseDraftFeishuBot(text: string): DraftFeishuBot | null {
  try {
    const parsed = JSON.parse(text) as {
      notifications?: { feishu_bot?: DraftFeishuBot };
    } | null;
    if (!parsed || typeof parsed !== "object") return null;
    return parsed.notifications?.feishu_bot ?? {};
  } catch {
    return null;
  }
}

// patchFeishuBot returns text with notifications.feishu_bot updated (the
// secret kept as it is unless a value is given). Empty strings are left
// out so a half-filled, disabled bot stays valid.
export function patchFeishuBot(
  text: string,
  patch: Partial<DraftFeishuBot>,
  secret?: string,
): string {
  const obj = JSON.parse(text) as Record<string, unknown>;
  const notif = (
    obj.notifications && typeof obj.notifications === "object"
      ? { ...(obj.notifications as Record<string, unknown>) }
      : {}
  ) as Record<string, unknown>;
  const cur = {
    ...((notif.feishu_bot && typeof notif.feishu_bot === "object"
      ? notif.feishu_bot
      : {}) as Record<string, unknown>),
    ...patch,
  } as Record<string, unknown>;
  if (secret) cur.app_secret = { $secret: { value: secret } };
  // An app id never holds spaces; a group name may, so it is sent as typed
  // and checked by pre-flight.
  const appId = cur.app_id;
  if (typeof appId === "string") cur.app_id = appId.trim();
  const deleteAs = cur.delete_as;
  if (typeof deleteAs === "string") cur.delete_as = deleteAs.trim();
  for (const k of ["app_id", "chat", "delete_as"]) if (!cur[k]) delete cur[k];
  if (!cur.lark) delete cur.lark;
  if (!cur.delete_apply) delete cur.delete_apply;
  cur.enabled = Boolean(cur.enabled);
  notif.feishu_bot = cur;
  obj.notifications = notif;
  return JSON.stringify(obj, null, 2);
}

export function FeishuBotForm({
  draft,
  onPatch,
  secret,
  setSecret,
}: {
  draft: DraftFeishuBot;
  onPatch: (p: Partial<DraftFeishuBot>) => void;
  secret: string;
  setSecret: (v: string) => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="space-y-2 rounded border border-bg-3 bg-bg-0/40 p-2.5 text-xs"
      data-testid="config-feishu-bot-section"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="font-semibold text-slate-200">
          {t("config.feishuBot.title")}
        </span>
        <label className="flex items-center gap-1 text-slate-300">
          <input
            type="checkbox"
            data-testid="feishu-bot-enabled"
            checked={Boolean(draft.enabled)}
            onChange={(e) => onPatch({ enabled: e.target.checked })}
          />
          {t("config.feishuBot.enabled")}
        </label>
      </div>
      <p className="text-[11px] text-slate-500">{t("config.feishuBot.hint")}</p>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        <label className="space-y-0.5 text-slate-400">
          <span>{t("config.feishuBot.appId")}</span>
          <Input
            autoComplete="off"
            data-testid="feishu-bot-app-id"
            value={draft.app_id ?? ""}
            placeholder={t("config.feishuBot.appIdPlaceholder")}
            onChange={(e) => onPatch({ app_id: e.target.value })}
          />
        </label>
        <label className="space-y-0.5 text-slate-400">
          <span>{t("config.feishuBot.appSecret")}</span>
          <Input
            type="password"
            autoComplete="off"
            data-testid="feishu-bot-app-secret"
            value={secret}
            onChange={(e) => setSecret(e.target.value)}
          />
          <span className="block text-[11px] text-slate-500">
            {draft.app_secret?.$secret?.set
              ? t("config.notify.secretKeep")
              : t("config.notify.secretEmpty")}
          </span>
        </label>
        <label className="space-y-0.5 text-slate-400">
          <span>{t("config.feishuBot.chat")}</span>
          <Input
            data-testid="feishu-bot-chat"
            value={draft.chat ?? ""}
            placeholder={t("config.feishuBot.chatPlaceholder")}
            onChange={(e) => onPatch({ chat: e.target.value })}
          />
        </label>
        <label className="flex items-center gap-1 self-end pb-2 text-slate-300">
          <input
            type="checkbox"
            data-testid="feishu-bot-lark"
            checked={Boolean(draft.lark)}
            onChange={(e) => onPatch({ lark: e.target.checked })}
          />
          {t("config.feishuBot.lark")}
        </label>
      </div>
      <p className="text-[11px] text-slate-500">
        {t("config.feishuBot.usage")}
      </p>
      <div className="space-y-1 border-t border-bg-3 pt-2">
        <span className="font-semibold text-slate-200">{t("config.feishuBot.pendingTitle")}</span>
        <p className="text-[11px] text-slate-500">{t("config.feishuBot.pendingHint")}</p>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <label className="flex items-center gap-1 self-end pb-2 text-slate-300">
            <input
              type="checkbox"
              data-testid="feishu-bot-delete-apply"
              checked={Boolean(draft.delete_apply)}
              onChange={(e) => onPatch({ delete_apply: e.target.checked })}
            />
            {t("config.feishuBot.deleteApply")}
          </label>
          <label className="space-y-0.5 text-slate-400">
            <span>{t("config.feishuBot.deleteAs")}</span>
            <Input
              autoComplete="off"
              data-testid="feishu-bot-delete-as"
              value={draft.delete_as ?? ""}
              placeholder={t("config.feishuBot.deleteAsPlaceholder")}
              onChange={(e) => onPatch({ delete_as: e.target.value })}
            />
          </label>
        </div>
      </div>
    </div>
  );
}
