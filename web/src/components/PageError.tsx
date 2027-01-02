import { Component, useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { onNewStream } from "@/live/live";
import { reload, reloadSoon, replaced } from "@/lib/version";

// PageError keeps an error in one page from leaving the window blank: it says
// so and loads the page anew by itself, as nobody stands in front of a big
// screen. Another page (at) is tried afresh. This is no key: that would build
// a page that is fine anew, and empty the boxes somebody is typing in.
export class PageError extends Component<{ at?: string; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  componentDidUpdate(was: { at?: string }) {
    if (this.state.failed && was.at !== this.props.at) this.setState({ failed: false });
  }
  render() {
    return this.state.failed ? <Failed /> : this.props.children;
  }
}

function Failed() {
  const { t } = useTranslation();
  useEffect(() => reloadSoon(), []);
  return (
    <div role="alert" className="flex min-h-[50vh] flex-col items-center justify-center gap-3 p-6 text-center text-slate-300" data-testid="page-error">
      <p>{t("common.pageError")}</p>
      <Button size="sm" onClick={reload} data-testid="page-reload">
        {t("common.reload")}
      </Button>
    </div>
  );
}

// useNewVersion tells when the server has another version of the pages. It asks
// when the live data starts again, which a restarted server does.
export function useNewVersion(): boolean {
  const [is, setIs] = useState(false);
  useEffect(() => {
    let off = false;
    const stop = onNewStream(() => {
      void replaced().then((yes) => {
        if (yes && !off) setIs(true);
      });
    });
    return () => {
      off = true;
      stop();
    };
  }, []);
  return is;
}

// A page that is only watched goes over to the new version by itself.
export function FollowVersion() {
  const is = useNewVersion();
  useEffect(() => (is ? reloadSoon() : undefined), [is]);
  return null;
}

// Where somebody may be in the middle of something it is offered.
export function NewVersion({ onReload }: { onReload: () => void }) {
  const { t } = useTranslation();
  return (
    <div role="status" className="flex flex-wrap items-center justify-center gap-x-3 gap-y-1 border-t border-bg-3 bg-bg-2 px-3 py-1 text-xs text-slate-200" data-testid="new-version">
      {t("common.newVersion")}
      <Button size="sm" variant="ghost" onClick={onReload} data-testid="new-version-reload">
        {t("common.reload")}
      </Button>
    </div>
  );
}
