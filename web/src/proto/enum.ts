import { useTranslation } from "react-i18next";

// UX-08: the display name of a machine value (role, mode, reason, state …)
// in the current language. A value without a translation is shown as is; a
// reason, which is a sentence for a person, as an unknown state. null or
// empty is "—".
export type EnumGroup = "role" | "haMode" | "haStatus" | "redundancy" | "reason" | "kind" | "identity" | "lifecycle" | "continuity" | "validity" | "port" | "source";

export function useEnum() {
  const { t, i18n } = useTranslation();
  return (group: EnumGroup, v: string | null | undefined): string => {
    if (!v) return "—";
    const k = `enum.${group}.${v}`;
    return i18n.exists(k) ? t(k as "enum.role.active") : group === "reason" ? t("enum.reason.unknown") : v;
  };
}
