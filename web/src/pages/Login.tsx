import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useLogin } from "@/lib/session";
import { BrandIcon } from "@/components/Brand";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ErrorText } from "@/components/ErrorText";

// Signing in happens where it is needed: the form stands in place of the
// page or tool that asks for an account, and gives way to it.
export function SignIn() {
  const { t } = useTranslation();
  const login = useLogin();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate({ username, password });
  };
  return (
    <div className="flex justify-center px-2 pb-12 pt-[12vh]" data-testid="sign-in">
      <div className="w-full max-w-sm">
        <h1 className="mb-6 flex items-center gap-3 text-[1.75rem] font-semibold leading-none text-slate-50">
          <BrandIcon size={44} />
          {t("common.appName")}
        </h1>
        <form className="space-y-3 border-t border-bg-3 pt-4" onSubmit={submit}>
          <label className="block space-y-1 text-xs text-slate-400">
            <span>{t("common.username")}</span>
            <Input name="username" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />
          </label>
          <label className="block space-y-1 text-xs text-slate-400">
            <span>{t("common.password")}</span>
            <Input name="password" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
          </label>
          <ErrorText error={login.error} />
          <Button type="submit" className="w-full" disabled={login.isPending} data-testid="login-submit">
            {t("common.signIn")}
          </Button>
        </form>
      </div>
    </div>
  );
}
