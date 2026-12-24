import { useState } from "react";
import { useTranslation } from "react-i18next";

// A box for a whole number, "" while empty. A text box to the browser: it
// has no arrows, and the wheel and the arrow keys leave the number alone.
// Anything but digits is not taken over (a pasted -2 does not become 2), and
// a number out of range is said at once.
export function NumberBox({
  value,
  onChange,
  range: [from, to],
  className,
  quiet,
  ...rest
}: {
  value: string;
  onChange: (v: string) => void;
  range: [number, number];
  className?: string;
  // The page says already what is wrong.
  quiet?: boolean;
  placeholder?: string;
  disabled?: boolean;
  "aria-label"?: string;
  "aria-invalid"?: boolean;
  "data-testid"?: string;
}) {
  const { t } = useTranslation();
  const [refused, setRefused] = useState(false);
  // An imported 12.5 can still be shortened.
  const takes = value.includes(".") ? /^\d*\.?\d*$/ : /^\d*$/;
  const n = Number(value);
  const out = value !== "" && !(n >= from && n <= to);
  const text = refused ? t("config.wholeNumber") : out ? t("config.bad.range", { from, to }) : "";
  return (
    <>
      <input
        {...rest}
        className={className}
        type="text"
        inputMode="numeric"
        autoComplete="off"
        value={value}
        aria-invalid={rest["aria-invalid"] || out}
        onBlur={() => setRefused(false)}
        onChange={(e) => {
          const v = e.target.value.trim();
          const ok = takes.test(v) && v.length <= 10;
          setRefused(!ok);
          if (ok) onChange(v);
        }}
      />
      {text && !quiet ? (
        <span className="block pt-1 text-xs text-state-critical" role="alert" data-testid={rest["data-testid"] ? `${rest["data-testid"]}-hint` : undefined}>
          {text}
        </span>
      ) : null}
    </>
  );
}
