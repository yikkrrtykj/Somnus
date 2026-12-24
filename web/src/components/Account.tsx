import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useMutation } from "@tanstack/react-query";
import { ErrorText } from "@/components/ErrorText";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";

// The server's rule (auth.MinPasswordLength).
const MIN = 12;

// Account: the name of who is signed in; a press changes their password.
export function Account({ name }: { name: string }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className="hidden rounded px-1 text-xs text-slate-400 hover:text-slate-200 hover:underline md:inline" title={t("account.change")} onClick={() => setOpen(true)} data-testid="signed-in">
        <span className="inline-block max-w-[12rem] truncate align-bottom">
          <span className="min-[1280px]:max-[1599px]:hidden">{t("common.signedInAs", { name: "" })}</span>
          {name}
        </span>
      </button>
      <Dialog open={open} onOpenChange={setOpen} title={t("account.change")} closeLabel={t("common.close")}>
        {open ? <PasswordForm name={name} onClose={() => setOpen(false)} /> : null}
      </Dialog>
    </>
  );
}

function PasswordForm({ name, onClose }: { name: string; onClose: () => void }) {
  const { t } = useTranslation();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const change = useMutation({ mutationFn: () => api("PUT", "/api/v2/me/password", { current, new: next }) });
  const short = next !== "" && [...next].length < MIN;
  const differs = again !== "" && again !== next;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!short && next === again) change.mutate();
  };
  if (change.isSuccess)
    return (
      <div className="space-y-3 text-sm" data-testid="password-changed">
        <p>{t("account.changed")}</p>
        <Button onClick={onClose}>{t("common.close")}</Button>
      </div>
    );
  return (
    <form className="space-y-3 text-sm" onSubmit={submit} data-testid="password-form">
      <input type="text" autoComplete="username" value={name} readOnly hidden />
      <label className="block space-y-1">
        <span className="text-xs text-slate-400">{t("account.current")}</span>
        <Input type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} autoFocus required data-testid="password-current" />
      </label>
      <label className="block space-y-1">
        <span className="text-xs text-slate-400">{t("account.next", { min: MIN })}</span>
        <Input type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} required data-testid="password-new" />
      </label>
      <label className="block space-y-1">
        <span className="text-xs text-slate-400">{t("account.again")}</span>
        <Input type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} required data-testid="password-again" />
      </label>
      {short || differs ? <p className="text-state-degraded">{t(short ? "account.short" : "account.differs", { min: MIN })}</p> : null}
      <ErrorText error={change.error} />
      <Button type="submit" disabled={change.isPending || !current || !next || short || next !== again} data-testid="password-save">
        {t("account.change")}
      </Button>
    </form>
  );
}
