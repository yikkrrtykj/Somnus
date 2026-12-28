import { ConfigPage } from "@/pages/Config";
import { IdentityNotice, usePendingReviews } from "@/pages/Identity";
import { WorkspacesPage } from "@/pages/configMore";

// The administration view: the configuration pages, and above
// them what only a person can decide about a device, while there is any.
// A role that may not configure sees the list of Workspaces.
export function ControlView({ ws, scope, role, onDirty, onOpenWorkspace }: { ws?: string; scope: string; role?: string | null; onDirty: (d: boolean) => void; onOpenWorkspace: (ws: string, draft?: string) => void }) {
  const canConfig = role === "admin" || role === "operator";
  const reviews = usePendingReviews(canConfig ? ws : undefined);
  return (
    <div className="flex flex-1 flex-col" data-testid="view-admin">
      {/* Before the first event there is only the way to make one. */}
      {!ws || !canConfig ? (
        <WorkspacesPage canManage={role === "admin"} onOpen={canConfig ? onOpenWorkspace : undefined} />
      ) : (
        <ConfigPage key={scope} ws={ws} onDirty={onDirty} onOpenWorkspace={onOpenWorkspace} reviews={<IdentityNotice ws={ws} reviews={reviews} />} />
      )}
    </div>
  );
}
