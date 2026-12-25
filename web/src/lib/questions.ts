import type { TFunction } from "i18next";
import type { Question } from "@/components/Ask";

// Leaving a configuration that is not applied, wherever one leaves it from.
export const leaveQuestion = (t: TFunction): Question => ({ text: t("config.leaveUnsaved"), yes: t("config.leaveYes"), no: t("config.leaveNo") });
