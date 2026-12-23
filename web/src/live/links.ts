import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { useSignedIn } from "@/lib/session";

// V2.0-E E5: the read-only UniFi controller link from the applied Workspace
// configuration. URL only; never credentials. The Grafana link is retired.
export interface ExternalLinks {
  unifi: string | null;
}

export function useExternalLinks(ws: string | undefined, enabled = true) {
  const signedIn = useSignedIn();
  return useQuery({
    queryKey: ["external-links", ws],
    enabled: !!ws && enabled && signedIn === true,
    staleTime: 60_000,
    queryFn: ({ signal }) =>
      api<ExternalLinks>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/external-links`, undefined, signal),
  });
}
