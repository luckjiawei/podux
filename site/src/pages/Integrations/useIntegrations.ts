import { useState, useEffect, useCallback, useRef } from "react";
import { useTranslation } from "react-i18next";
import { apiDelete, apiGet, apiPost } from "../../lib/api";
import { type PublishStatusItem, type PublishStatusResponse } from "../../lib/publishStatus";
import { toast } from "sonner";

export interface Integration {
  id: string;
  name: string;
  integrationsType: "cloudflare";
  metadata: Record<string, unknown>;
  credentials: string;
  status: "active" | "invalid" | "expired" | "deleting" | "cleanup_failed";
  created: string;
  updated: string;
}

interface IntegrationListResponse {
  page: number;
  perPage: number;
  totalItems: number;
  totalPages: number;
  items: Integration[];
}

async function readError(res: Response, fallback: string): Promise<string> {
  try {
    const data = await res.json();
    if (data?.error) return String(data.error);
  } catch {
    // ignore non-JSON bodies
  }
  return fallback;
}

export function useIntegrations() {
  const { t } = useTranslation();
  const [integrations, setIntegrations] = useState<Integration[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const initializedRef = useRef(false);
  const integrationsRef = useRef<Integration[]>([]);

  const [page, setPage] = useState(1);
  const [totalPages, setTotalPages] = useState(1);
  const PER_PAGE = 10;

  const [search, setSearch] = useState("");

  // Runtime state comes from the backend (/api/cloudflare/status), never guessed
  // from the last action.
  const [running, setRunning] = useState<Record<string, boolean>>({});
  const [busyId, setBusyId] = useState<string | null>(null);
  const [logsId, setLogsId] = useState<string | null>(null);
  const [publishById, setPublishById] = useState<Record<string, PublishStatusItem[]>>({});

  const fetchStatuses = useCallback(async (items: Integration[]) => {
    const cloudflareItems = items.filter((item) => item.integrationsType === "cloudflare");
    if (cloudflareItems.length === 0) {
      setRunning({});
      return;
    }
    const results = await Promise.all(
      cloudflareItems.map(async (item) => {
        try {
          const res = await apiGet(`/api/cloudflare/status?id=${item.id}`);
          if (!res.ok) return [item.id, false] as const;
          const data = await res.json();
          return [item.id, !!data.running] as const;
        } catch {
          return [item.id, false] as const;
        }
      })
    );
    setRunning(Object.fromEntries(results));
  }, []);

  // Live publish state per integration. Cloudflare is called once per
  // integration, not once per hostname; a failed check simply leaves the row
  // without a status instead of breaking the page.
  const fetchPublishStatuses = useCallback(async (items: Integration[]) => {
    const targets = items.filter(
      (item) => item.integrationsType === "cloudflare" && item.status === "active"
    );
    if (targets.length === 0) {
      setPublishById({});
      return;
    }
    const results = await Promise.all(
      targets.map(async (item) => {
        try {
          const res = await apiGet(`/api/integrations/${item.id}/dns-status`);
          if (!res.ok) return [item.id, [] as PublishStatusItem[]] as const;
          const data = (await res.json()) as PublishStatusResponse;
          return [item.id, data.items ?? []] as const;
        } catch {
          return [item.id, [] as PublishStatusItem[]] as const;
        }
      })
    );
    setPublishById(Object.fromEntries(results));
  }, []);

  const fetchIntegrations = useCallback(
    async (isRefresh = false) => {
      try {
        if (!initializedRef.current) {
          setLoading(true);
        } else if (isRefresh) {
          setRefreshing(true);
        }

        const params = new URLSearchParams({
          page: String(page),
          perPage: String(PER_PAGE),
        });
        if (search) {
          params.set("search", search);
        }

        const res = await apiGet(`/api/integrations?${params.toString()}`);
        if (!res.ok) {
          throw new Error(await readError(res, t("integration.fetchFailed")));
        }
        const result = (await res.json()) as IntegrationListResponse;

        setIntegrations(result.items);
        integrationsRef.current = result.items;
        setTotalPages(result.totalPages);
        initializedRef.current = true;
        void fetchStatuses(result.items);
        void fetchPublishStatuses(result.items);
      } catch (err) {
        if ((err as any)?.isAbort) return;
        toast.error(err instanceof Error ? err.message : t("integration.fetchFailed"));
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [page, search, t, fetchStatuses, fetchPublishStatuses]
  );

  useEffect(() => {
    setPage(1);
    if (initializedRef.current) {
      setLoading(true);
    }
  }, [search]);

  useEffect(() => {
    const timer = setTimeout(() => {
      fetchIntegrations();
    }, 300);
    return () => clearTimeout(timer);
  }, [fetchIntegrations]);

  // Keep the runtime badges fresh while the page is open.
  useEffect(() => {
    const timer = setInterval(() => {
      void fetchStatuses(integrationsRef.current);
    }, 10000);
    return () => clearInterval(timer);
  }, [fetchStatuses]);

  const [validatingId, setValidatingId] = useState<string | null>(null);
  const [syncingId, setSyncingId] = useState<string | null>(null);
  const [retryingId, setRetryingId] = useState<string | null>(null);

  const deleteIntegration = async (id: string) => {
    try {
      const res = await apiDelete(`/api/integrations/${id}`);
      if (!res.ok) {
        throw new Error(await readError(res, t("integration.deleteFailed")));
      }
      await fetchIntegrations();
      toast.success(t("integration.deleteSuccess"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.deleteFailed"));
    }
  };

  // Retries the background cleanup of a record whose Cloudflare tunnel removal
  // failed. The record is only deleted when the backend returns 200.
  const retryCleanup = async (id: string) => {
    try {
      setRetryingId(id);
      const res = await apiPost(`/api/integrations/${id}/retry-cleanup`, {});
      if (!res.ok) {
        throw new Error(await readError(res, t("integration.retryCleanupFailed")));
      }
      toast.success(t("integration.retryCleanupSuccess"));
      await fetchIntegrations();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.retryCleanupFailed"));
      await fetchIntegrations();
    } finally {
      setRetryingId(null);
    }
  };

  const validateIntegration = async (id: string) => {
    try {
      setValidatingId(id);
      const res = await apiPost("/api/integrations/validate", { id });
      if (!res.ok) {
        const data = await res.json();
        toast.error(data.error || t("integration.validationFailed"));
      } else {
        toast.success(t("integration.validationSuccessful"));
      }
      await fetchIntegrations();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.validationFailed"));
    } finally {
      setValidatingId(null);
    }
  };

  const startTunnel = async (id: string) => {
    try {
      setBusyId(id);
      const res = await apiPost("/api/cloudflare/launch", { id });
      if (!res.ok) {
        throw new Error(await readError(res, t("integration.startFailed")));
      }
      toast.success(t("integration.startSuccess"));
      await fetchStatuses(integrationsRef.current);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.startFailed"));
    } finally {
      setBusyId(null);
    }
  };

  const stopTunnel = async (id: string) => {
    try {
      setBusyId(id);
      const res = await apiPost("/api/cloudflare/terminate", { id });
      if (!res.ok) {
        throw new Error(await readError(res, t("integration.stopFailed")));
      }
      toast.success(t("integration.stopSuccess"));
      // The process exits asynchronously; give it a moment before re-reading.
      await new Promise((resolve) => setTimeout(resolve, 700));
      await fetchStatuses(integrationsRef.current);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.stopFailed"));
    } finally {
      setBusyId(null);
    }
  };

  // Reruns CNAME reconciliation for one Cloudflare integration. Conflicts are a
  // normal outcome (the foreign record is left untouched), so they are reported
  // as a warning with the hostnames instead of an error toast.
  const syncDns = async (id: string) => {
    try {
      setSyncingId(id);
      const res = await apiPost("/api/integrations/sync-dns", { id });
      const data = await res.json();
      if (!res.ok) {
        throw new Error(data?.error || t("integration.syncDnsFailed"));
      }

      toast.success(
        t("integration.syncDnsSuccess", {
          created: data.created ?? 0,
          updated: data.updated ?? 0,
          noop: data.noop ?? 0,
        })
      );

      const conflicts: string[] = data.conflictHostnames ?? [];
      if (conflicts.length > 0) {
        toast.warning(t("integration.syncDnsConflicts"), {
          description: conflicts.join(", "),
        });
      }
      const errors: string[] = data.details ?? [];
      if ((data.errors ?? 0) > 0 && errors.length > 0) {
        toast.error(t("integration.syncDnsFailed"), {
          description: errors.join("\n"),
        });
      }

      await fetchIntegrations();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.syncDnsFailed"));
    } finally {
      setSyncingId(null);
    }
  };

  return {
    integrations,
    loading,
    refreshing,
    deleteIntegration,
    validateIntegration,
    validatingId,
    syncingId,
    syncDns,
    retryingId,
    retryCleanup,
    running,
    busyId,
    publishById,
    startTunnel,
    stopTunnel,
    logsId,
    openLogs: (id: string) => setLogsId(id),
    closeLogs: () => setLogsId(null),
    page,
    setPage,
    totalPages,
    search,
    setSearch,
    refreshIntegrations: () => fetchIntegrations(true),
  };
}
