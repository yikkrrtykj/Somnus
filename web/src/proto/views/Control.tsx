import { useTranslation } from "react-i18next";
import { ConfigPage } from "@/pages/Config";
import { IdentityNotice, IdentityPage, usePendingReviews } from "@/pages/Identity";
import { ImportPage, WorkspacesPage } from "@/pages/configMore";
import { button } from "@/pages/form";
import { setParam, useHashRoute } from "../time";

// The administration view: the configuration pages, and the identity
// reviews, which show themselves only while there is something to decide.
// A role that may not configure sees the list of Workspaces.
export function ControlView({ ws, scope, role, onDirty, guarded, onOpenWorkspace }: { ws?: string; scope: string; role?: string | null; onDirty: (d: boolean) => void; guarded: (fn: () => void) => () => void; onOpenWorkspace: (ws: string, draft?: string) => void }) {
  const { t } = useTranslation();
  const { params } = useHashRoute();
  const canConfig = role === "admin" || role === "operator";
  const reviews = usePendingReviews(canConfig ? ws : undefined);
  return (
    <div data-testid="view-admin">
      {/* Before the first event there is only the way to make one. */}
      {!ws || !canConfig ? (
        <>
          <WorkspacesPage canManage={role === "admin"} onOpen={canConfig ? onOpenWorkspace : undefined} />
          {role === "admin" ? <ImportPage onOpen={onOpenWorkspace} /> : null}
        </>
      ) : params.get("tab") === "identity" ? (
        <div className="space-y-3">
          <button type="button" className={button} onClick={() => setParam("tab", undefined)} data-testid="identity-back">
            {t("config.back")}
          </button>
          <IdentityPage key={scope} ws={ws} canDecide={canConfig} />
        </div>
      ) : (
        <ConfigPage key={scope} ws={ws} onDirty={onDirty} onOpenWorkspace={onOpenWorkspace} reviews={<IdentityNotice ws={ws} reviews={reviews} onOpen={guarded(() => setParam("tab", "identity"))} />} />
      )}
    </div>
  );
}
