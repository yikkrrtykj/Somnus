import { useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import { Button } from "@/components/ui/button";

// One question of the console at a time, in the page's own look. ask() is
// what window.confirm was: true only when the person chose to go on.
export interface Question {
  text: string;
  yes: string;
  no?: string;
}

let current: { q: Question; done: (yes: boolean) => void } | null = null;
const heard = new Set<() => void>();
const set = (next: typeof current) => {
  current = next;
  heard.forEach((f) => f());
};

export function ask(q: Question): Promise<boolean> {
  current?.done(false);
  return new Promise((done) => set({ q, done }));
}

function answer(yes: boolean) {
  const was = current;
  set(null);
  was?.done(yes);
}

const subscribe = (f: () => void) => {
  heard.add(f);
  return () => void heard.delete(f);
};

export function AskHost() {
  const { t } = useTranslation();
  const open = useSyncExternalStore(subscribe, () => current);
  if (!open) return null;
  return (
    <DialogPrimitive.Root open onOpenChange={(o) => !o && answer(false)}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="fixed inset-0 z-[60] bg-black/60" />
        <DialogPrimitive.Content role="alertdialog" aria-describedby={undefined} className="fixed left-1/2 top-1/2 z-[61] w-[min(92vw,24rem)] -translate-x-1/2 -translate-y-1/2 rounded-lg border border-bg-3 bg-bg-2 p-5 shadow-xl" data-testid="ask">
          <DialogPrimitive.Title className="text-base font-semibold leading-relaxed text-slate-100">{open.q.text}</DialogPrimitive.Title>
          <div className="mt-5 flex justify-end gap-2">
            <Button variant="outline" onClick={() => answer(false)} data-testid="ask-no">
              {open.q.no ?? t("common.cancel")}
            </Button>
            <Button variant="danger" onClick={() => answer(true)} data-testid="ask-yes">
              {open.q.yes}
            </Button>
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
