// Shared types and presentation helpers for the Cloudflare publish status
// reported by GET /api/integrations/{id}/dns-status. Kept in one place so the
// proxy list and the integration list describe the same state the same way.

export interface PublishStatusItem {
  proxyId: string;
  proxyName: string;
  hostname: string;
  ingressState: "ok" | "missing" | "unknown";
  dnsState: "ok" | "missing" | "mismatch" | "not-proxied" | "unknown";
  expectedTarget: string;
  actualTarget: string;
  errorKind?: "permission" | "zone" | "network" | "unknown";
  error?: string;
  checkedAt: string;
}

export interface PublishStatusResponse {
  integrationId: string;
  tunnelId: string;
  checkedAt: string;
  items: PublishStatusItem[];
}

export type PublishState = "ok" | "ingress-missing" | "dns-missing" | "error" | "unknown";

// summarizePublish collapses the per-hostname checks into one badge. Any
// unknown state wins (the check itself failed), then a missing tunnel route,
// then a DNS problem, and only a fully clean result is "ok".
export function summarizePublish(items?: PublishStatusItem[]): PublishState {
  if (!items || items.length === 0) return "unknown";
  if (items.some((item) => item.ingressState === "unknown" || item.dnsState === "unknown"))
    return "error";
  if (items.every((item) => item.ingressState === "ok" && item.dnsState === "ok")) return "ok";
  if (items.some((item) => item.ingressState !== "ok")) return "ingress-missing";
  return "dns-missing";
}
