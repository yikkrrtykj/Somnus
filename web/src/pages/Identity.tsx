import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Gavel } from "lucide-react";
import { api, requestKey } from "@/lib/api";
import { Card, CardBody, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { ErrorText } from "@/components/ErrorText";
import { fmtStampDateTime } from "@/proto/format";

interface Review {
  id: string;
  subject: string;
  conflict_type: string;
  candidates: string[];
  state: string;
  occurrences: number;
  revision: number;
  last_seen: string;
}

const DECISIONS = ["confirmed_same", "confirmed_replacement", "kept_separate", "evidence_rejected"] as const;
type Decision = (typeof DECISIONS)[number];
const NEEDS_TARGET: ReadonlySet<Decision> = new Set(["confirmed_same", "confirmed_replacement"]);

// C6: identity review list and the four decisions. The decision carries
// the review revision it was made on (a stale decision gets 409) and a
// request key (a repeated click returns the recorded result). Viewer and
// Kiosk never reach this page; the server enforces RBAC either way.
export function IdentityPage({ ws, canDecide }: { ws: string; canDecide: boolean }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/identity-reviews`;
  const [state, setState] = useState("pending");
  const reviews = useQuery({ queryKey: ["reviews", ws, state], queryFn: ({ signal }) => api<Review[]>("GET", `${base}?state=${state}&limit=100`, undefined, signal) });
  const [open, setOpen] = useState<Review>();
  const [decision, setDecision] = useState<Decision>("confirmed_same");
  const [target, setTarget] = useState("");
  const [key, setKey] = useState("");
  const decide = useMutation({
    mutationFn: (r: Review) =>
      api("POST", `${base}/${encodeURIComponent(r.id)}/decisions`, {
        decision,
        expected_revision: r.revision,
        target_device_id: NEEDS_TARGET.has(decision) ? target : undefined,
        request_key: key,
      }),
    onSuccess: () => {
      setOpen(undefined);
      void qc.invalidateQueries({ queryKey: ["reviews", ws] });
    },
  });
  const begin = (r: Review) => {
    setOpen(r);
    setDecision("confirmed_same");
    setTarget(r.candidates[0] ?? "");
    setKey(requestKey("ui-review"));
    decide.reset();
  };
  const conflictLabel = (c: string) => (i18n.exists(`identity.conflict.${c}`) ? t(`identity.conflict.${c}` as "identity.conflict.other") : t("identity.conflict.other"));

  return (
    <Card data-testid="identity-page">
      <CardHeader>
        <CardTitle>{t("identity.title")}</CardTitle>
        <Select
          testId="review-state"
          label={t("identity.state")}
          value={state}
          onValueChange={setState}
          options={(["pending", "resolved"] as const).map((s) => ({ value: s, label: t(`identity.reviewState.${s}`) }))}
        />
      </CardHeader>
      <CardBody className="space-y-2">
        {!canDecide ? <p className="text-xs text-slate-400">{t("identity.noPermission")}</p> : null}
        <ErrorText error={reviews.error} />
        {reviews.data?.length === 0 ? <p className="text-xs text-slate-500">{t("common.empty")}</p> : null}
        {reviews.data && reviews.data.length > 0 ? (
          <div className="relative overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="text-slate-400">
                <tr>
                  <th className="py-1 font-normal">{t("identity.subject")}</th>
                  <th className="py-1 font-normal">{t("identity.conflictType")}</th>
                  <th className="py-1 font-normal">{t("identity.candidates")}</th>
                  <th className="py-1 font-normal">{t("identity.occurrences")}</th>
                  <th className="py-1 font-normal">{t("identity.lastSeen")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {reviews.data.map((r) => (
                  <tr key={r.id} className="border-t border-bg-3" data-testid="review-row">
                    <td className="py-1 font-mono">{r.subject}</td>
                    <td className="py-1">
                      <Badge tone="degraded">{conflictLabel(r.conflict_type)}</Badge>
                    </td>
                    <td className="py-1 font-mono">{r.candidates.join(", ")}</td>
                    <td className="py-1 font-mono">{r.occurrences}</td>
                    <td className="py-1 tabular-nums text-slate-400">{fmtStampDateTime(r.last_seen, i18n.language)}</td>
                    <td className="py-1 text-right">
                      {canDecide && r.state === "pending" ? (
                        <Button size="sm" variant="outline" data-testid="review-decide" onClick={() => begin(r)}>
                          <Gavel className="h-3.5 w-3.5" aria-hidden />
                          {t("identity.decide")}
                        </Button>
                      ) : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : null}
      </CardBody>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(undefined)} title={t("identity.decide")} closeLabel={t("common.close")}>
        {open ? (
          <div className="space-y-3 text-sm">
            <p className="font-mono text-xs text-slate-400">{open.subject}</p>
            <Select
              testId="decision-select"
              label={t("identity.decide")}
              value={decision}
              onValueChange={(v) => setDecision(v as Decision)}
              options={DECISIONS.map((d) => ({ value: d, label: t(`identity.decision.${d}`) }))}
              className="w-full"
            />
            {NEEDS_TARGET.has(decision) ? (
              <Select
                testId="target-select"
                label={t("identity.target")}
                value={target}
                onValueChange={setTarget}
                options={open.candidates.map((c) => ({ value: c, label: c }))}
                className="w-full"
              />
            ) : null}
            <ErrorText error={decide.error} />
            <div className="flex justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setOpen(undefined)}>
                {t("common.cancel")}
              </Button>
              <Button size="sm" data-testid="decision-confirm" disabled={decide.isPending || (NEEDS_TARGET.has(decision) && !target)} onClick={() => decide.mutate(open)}>
                {t("common.confirm")}
              </Button>
            </div>
          </div>
        ) : null}
      </Dialog>
    </Card>
  );
}

interface ReviewDetail extends Review {
  evidence: { management_address?: string; hostname?: string };
  candidate_devices: { device_id: string; display_name: string }[];
  available_decisions: string[];
}

export function usePendingReviews(ws?: string): Review[] {
  const q = useQuery({
    queryKey: ["reviews", ws, "pending"],
    queryFn: ({ signal }) => api<Review[]>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/identity-reviews?state=pending&limit=100`, undefined, signal),
    enabled: !!ws,
    refetchInterval: 60_000,
  });
  return (ws && q.data) || [];
}

// One line above the management pages while a device waits for a decision:
// the usual case (another device answers at a known address) is decided
// here, everything else on the identity page.
export function IdentityNotice({ ws, reviews, onOpen }: { ws: string; reviews: Review[]; onOpen: () => void }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const first = reviews.find((r) => r.subject === "device") ?? reviews[0];
  const base = `/api/v2/workspaces/${encodeURIComponent(ws)}/identity-reviews`;
  const q = useQuery({
    queryKey: ["reviews", ws, "detail", first?.id, first?.revision],
    queryFn: ({ signal }) => api<ReviewDetail>("GET", `${base}/${encodeURIComponent(first?.id ?? "")}`, undefined, signal),
    enabled: !!first,
  });
  const decide = useMutation({
    mutationFn: (v: { review: ReviewDetail; decision: Decision; target: string; key: string }) =>
      api("POST", `${base}/${encodeURIComponent(v.review.id)}/decisions`, { decision: v.decision, expected_revision: v.review.revision, target_device_id: v.target, request_key: v.key }),
    onSettled: () => void qc.invalidateQueries({ queryKey: ["reviews", ws] }),
  });
  if (!first) return null;
  const d = q.data;
  const old = d?.candidate_devices.length === 1 ? d.candidate_devices[0] : undefined;
  const address = d?.evidence.management_address;
  const simple = !!d && !!old && !!address && d.available_decisions.includes("confirmed_replacement") && d.available_decisions.includes("confirmed_same");
  const conflict = i18n.exists(`identity.conflict.${first.conflict_type}`) ? t(`identity.conflict.${first.conflict_type}` as "identity.conflict.other") : t("identity.conflict.other");
  const choose = (decision: Decision) => {
    if (!d || !old || !window.confirm(t(`identity.notice.ask.${decision}` as "identity.notice.ask.confirmed_same", { address, name: old.display_name || address }))) return;
    decide.mutate({ review: d, decision, target: old.device_id, key: requestKey("ui-review") });
  };
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 border-y border-bg-3 px-2 py-2 text-sm" data-testid="identity-notice">
      <span className="font-semibold text-state-degraded">{t("identity.notice.count", { n: reviews.length })}</span>
      {simple ? <span className="text-slate-200">{t("identity.notice.was", { address, name: old.display_name || address, conflict })}</span> : null}
      <ErrorText error={decide.error} />
      <span className="ml-auto flex flex-wrap gap-2">
        {simple ? (
          <>
            <Button size="sm" variant="outline" disabled={decide.isPending} onClick={() => choose("confirmed_replacement")} data-testid="identity-notice-new">
              {t("identity.notice.replaced")}
            </Button>
            <Button size="sm" variant="outline" disabled={decide.isPending} onClick={() => choose("confirmed_same")} data-testid="identity-notice-same">
              {t("identity.notice.same")}
            </Button>
          </>
        ) : null}
        {!simple || reviews.length > 1 ? (
          <Button size="sm" variant="ghost" onClick={onOpen} data-testid="identity-notice-open">
            {t("identity.notice.open")}
          </Button>
        ) : null}
      </span>
    </div>
  );
}
