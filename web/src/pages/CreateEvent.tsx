import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Workspace } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { ErrorText } from "@/components/ErrorText";

interface Lifecycle {
  state: string;
  generation: number;
}

// eventId is the identifier of the n-th event created on a day: the operator
// only types a name, which can be changed later; the identifier stays.
export function eventId(day: Date, n: number): string {
  const p = (v: number) => String(v).padStart(2, "0");
  const base = `event-${day.getFullYear()}${p(day.getMonth() + 1)}${p(day.getDate())}`;
  return n > 1 ? `${base}-${n}` : base;
}

const MAX_TRIES = 20;

// createEvent creates a Workspace under the first free identifier of today
// and enables it. An identifier in use (also one of a deleted Workspace,
// which no list shows) answers 409 and the next one is tried. A Workspace
// that could not be enabled is still returned: its row has an Enable button.
async function createEvent(name: string): Promise<Workspace> {
  const today = new Date();
  for (let n = 1; ; n++) {
    let ws: Workspace;
    try {
      ws = await api<Workspace>("POST", "/api/v2/workspaces", { id: eventId(today, n), name });
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && n < MAX_TRIES) continue;
      throw e;
    }
    const base = `/api/v2/workspaces/${encodeURIComponent(ws.id)}/lifecycle`;
    try {
      const lc = await api<Lifecycle>("GET", base);
      await api("POST", `${base}/transitions`, { to: "active", expected_generation: lc.generation });
    } catch {
      // Left disabled; the Workspace list shows it with its Enable button.
    }
    return ws;
  }
}

// CreateEventForm is the one field a new event needs. Everything else has a
// default and is filled in on the configuration page.
export function CreateEventForm({ onCreated }: { onCreated: (ws: Workspace) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const create = useMutation({
    mutationFn: () => createEvent(name.trim()),
    onSuccess: async (ws) => {
      await qc.invalidateQueries({ queryKey: ["workspaces"] });
      onCreated(ws);
    },
  });
  const ready = name.trim() !== "" && !create.isPending;
  return (
    <form
      data-testid="event-create"
      onSubmit={(e) => {
        e.preventDefault();
        if (ready) create.mutate();
      }}
    >
      <div className="flex flex-wrap items-end gap-2">
        <label className="grid min-w-[14rem] flex-1 gap-1 text-xs text-slate-400">
          {t("createEvent.name")}
          <input
            className="h-8 rounded border border-bg-3 bg-bg-0 px-2 text-sm text-slate-200"
            value={name}
            maxLength={40}
            onChange={(e) => setName(e.target.value)}
            data-testid="event-create-name"
          />
        </label>
        <Button type="submit" disabled={!ready} data-testid="event-create-submit">
          {t("createEvent.submit")}
        </Button>
      </div>
      <ErrorText error={create.error} />
    </form>
  );
}

// FirstEvent is the whole page of an installation without any event yet.
export function FirstEvent({ onCreated }: { onCreated: (ws: Workspace) => void }) {
  const { t } = useTranslation();
  return (
    <section className="mx-auto mt-10 w-full max-w-md border border-bg-3 p-4" data-testid="first-event">
      <h1 className="mb-1 text-base font-semibold text-slate-100">{t("createEvent.firstTitle")}</h1>
      <p className="mb-3 text-xs text-slate-400">{t("createEvent.firstHint")}</p>
      <CreateEventForm onCreated={onCreated} />
    </section>
  );
}
