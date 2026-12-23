import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, requestKey } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { ErrorText } from "@/components/ErrorText";

export interface Review {
  id: string;
  subject: string;
  conflict_type: string;
  candidates: string[];
  decidable: boolean;
  revision: number;
}

interface ReviewDetail extends Review {
  evidence: { management_address?: string; other?: { management_address?: string; name?: string; kind?: string } };
  candidate_devices: { device_id: string; display_name: string }[];
}

type Decision = "confirmed_same" | "confirmed_replacement" | "kept_separate" | "evidence_rejected";

const reviewsOf = (ws: string) => `/api/v2/workspaces/${encodeURIComponent(ws)}/identity-reviews`;

// The questions only a person can answer. Records the devices settle
// themselves are not among them.
export function usePendingReviews(ws?: string): Review[] {
  const q = useQuery({
    queryKey: ["reviews", ws, "decidable"],
    queryFn: ({ signal }) => api<Review[]>("GET", `${reviewsOf(ws ?? "")}?state=decidable&limit=100`, undefined, signal),
    enabled: !!ws,
    refetchInterval: 60_000,
  });
  return (ws && q.data) || [];
}

// How many questions stand above the configuration at a time.
const SHOWN = 5;

export function IdentityNotice({ ws, reviews }: { ws: string; reviews: Review[] }) {
  if (!reviews.length) return null;
  return (
    <div className="divide-y divide-bg-3 border-y border-bg-3 text-sm" data-testid="identity-notice">
      {reviews.slice(0, SHOWN).map((r) => (
        <Question key={r.id} ws={ws} review={r} />
      ))}
    </div>
  );
}

// One question: what is at the address now, and whether it is the device
// known from there. The decision carries the revision it was made on (a
// stale one gets 409) and a request key (a repeated click is one decision).
function Question({ ws, review }: { ws: string; review: Review }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["reviews", ws, "detail", review.id, review.revision],
    queryFn: ({ signal }) => api<ReviewDetail>("GET", `${reviewsOf(ws)}/${encodeURIComponent(review.id)}`, undefined, signal),
  });
  const decide = useMutation({
    mutationFn: (v: { decision: Decision; target?: string; key: string }) =>
      api("POST", `${reviewsOf(ws)}/${encodeURIComponent(review.id)}/decisions`, { decision: v.decision, expected_revision: review.revision, target_device_id: v.target, request_key: v.key }),
    onSettled: () => void qc.invalidateQueries({ queryKey: ["reviews", ws] }),
  });
  const d = q.data;
  if (!d) return <ErrorText error={q.error} />;
  const choose = (decision: Decision, target?: string) => () => decide.mutate({ decision, target, key: requestKey("ui-review") });
  const choice = (id: string, text: string, onClick: () => void) => (
    <Button key={id} size="sm" variant="outline" disabled={decide.isPending} onClick={onClick} data-testid={`identity-${id}`}>
      {text}
    </Button>
  );
  const other = d.evidence.other;
  const address = d.evidence.management_address ?? other?.management_address ?? "";
  const known = d.candidate_devices.map((c) => ({ id: c.device_id, name: c.display_name || c.device_id }));
  // The other answers are refused while another device still holds part of
  // what was read, so a device question always has one that changes nothing.
  const neither = choice("keep", t("identity.keep"), choose("kept_separate"));
  const one = known.length === 1 ? known[0] : undefined;
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-2 py-2" data-testid="identity-question">
      <span className="text-slate-200">
        {d.subject === "port"
          ? t("identity.port", { address, port: other?.name ?? "", kind: t(`identity.portKind.${other?.kind === "lag" || other?.kind === "physical" ? other.kind : "logical"}`) })
          : one
            ? t("identity.device", { address, name: one.name })
            : t("identity.devices", { address })}
      </span>
      <ErrorText error={decide.error} />
      <span className="ml-auto flex flex-wrap gap-2">
        {d.subject === "port"
          ? [choice("same", t("identity.portNow"), choose("confirmed_same")), choice("before", t("identity.portBefore"), choose("evidence_rejected"))]
          : one
            ? [choice("same", t("identity.same"), choose("confirmed_same", one.id)), choice("new", t("identity.replaced"), choose("confirmed_replacement", one.id)), neither]
            : [
                ...known.flatMap((k) => [
                  choice(`same-${k.id}`, t("identity.sameAs", { name: k.name }), choose("confirmed_same", k.id)),
                  choice(`new-${k.id}`, t("identity.replacedOf", { name: k.name }), choose("confirmed_replacement", k.id)),
                ]),
                neither,
              ]}
      </span>
    </div>
  );
}
