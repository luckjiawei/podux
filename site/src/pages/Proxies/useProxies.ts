import { useState, useEffect, useCallback, useRef } from "react";
import { useTranslation } from "react-i18next";
import pb from "../../lib/pocketbase";
import { apiGet, apiPost } from "../../lib/api";
import { type PublishStatusItem, type PublishStatusResponse } from "../../lib/publishStatus";
import { toast } from "sonner";

export type { PublishStatusItem } from "../../lib/publishStatus";

export interface Proxy {
  id: string;
  tunnelId: string;
  tunnelType: string; // sourced from th_tunnels.type (e.g. "frp", "cloudflare")
  integrationId: string; // sourced from th_tunnels.integrationId (cloudflare only)
  serverId: string;
  proxyType: "tcp" | "udp" | "http" | "https";
  name?: string;
  localIP?: string;
  localPort?: string;
  remotePort?: string;
  subdomain?: string;
  customDomains?: string[];
  transport?: Record<string, boolean>;
  description?: string;
  status: "enabled" | "disabled";
  bootStatus: "online" | "offline";
  created: string;
  updated: string;
}

export function useProxies() {
  const { t } = useTranslation();
  const [proxies, setProxies] = useState<Proxy[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const initializedRef = useRef(false);
  const [publishById, setPublishById] = useState<Record<string, PublishStatusItem[]>>({});
  const [resyncingId, setResyncingId] = useState<string | null>(null);

  const [page, setPage] = useState(1);
  const [totalPages, setTotalPages] = useState(1);
  const [totalItems, setTotalItems] = useState(0);
  const [onlineCount, setOnlineCount] = useState(0);
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const PER_PAGE = 10;

  useEffect(() => {
    const timer = setTimeout(() => setDebouncedSearch(search), 300);
    return () => clearTimeout(timer);
  }, [search]);

  useEffect(() => {
    setPage(1);
  }, [debouncedSearch]);

  const fetchPublishStatuses = useCallback(async (items: Proxy[]) => {
    const integrationIds = Array.from(
      new Set(
        items
          .filter((p) => p.tunnelType === "cloudflare" && p.integrationId)
          .map((p) => p.integrationId)
      )
    );
    if (integrationIds.length === 0) {
      setPublishById({});
      return;
    }

    const next: Record<string, PublishStatusItem[]> = {};
    await Promise.all(
      integrationIds.map(async (integrationId) => {
        try {
          const res = await apiGet(`/api/integrations/${integrationId}/dns-status`);
          if (!res.ok) return;
          const data = (await res.json()) as PublishStatusResponse;
          for (const item of data.items ?? []) {
            if (!item.proxyId) continue;
            (next[item.proxyId] ||= []).push(item);
          }
        } catch {
          // Status is advisory; a failed check leaves that row as "unknown".
        }
      })
    );
    setPublishById(next);
  }, []);

  const fetchProxies = useCallback(
    async (isRefresh = false, includeStatus = true) => {
      try {
        if (!initializedRef.current) {
          setLoading(true);
        } else if (isRefresh) {
          setRefreshing(true);
        }

        const searchFilter = debouncedSearch
          ? `name ~ "${debouncedSearch}" || localIP ~ "${debouncedSearch}" || remotePort ~ "${debouncedSearch}"`
          : "";

        const [result, onlineResult] = await Promise.all([
          pb.collection("fh_proxies").getList(page, PER_PAGE, {
            sort: "-created",
            expand: "serverId,tunnelId",
            filter: searchFilter,
          }),
          pb.collection("fh_proxies").getList(1, 1, {
            filter: 'bootStatus = "online"',
          }),
        ]);
        const items: Proxy[] = result.items.map((item: any) => ({
          ...item,
          tunnelType: item.expand?.tunnelId?.type ?? "",
          integrationId: item.expand?.tunnelId?.integrationId ?? "",
        }));
        setProxies(items);
        setTotalPages(result.totalPages);
        setTotalItems(result.totalItems);
        setOnlineCount(onlineResult.totalItems);
        initializedRef.current = true;
        if (includeStatus) {
          void fetchPublishStatuses(items);
        }
      } catch (err) {
        if ((err as Record<string, unknown>)?.isAbort) return;
        toast.error(err instanceof Error ? err.message : "Failed to fetch proxies");
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [page, debouncedSearch, fetchPublishStatuses]
  );

  useEffect(() => {
    fetchProxies();
  }, [fetchProxies]);

  useEffect(() => {
    const interval = setInterval(() => {
      // The 5s refresh only updates row data; live CF status checks would hit
      // the Cloudflare API far too often, so they run on load and on demand.
      fetchProxies(true, false);
    }, 5000);
    return () => clearInterval(interval);
  }, [fetchProxies]);

  const deleteProxy = async (id: string) => {
    const proxy = proxies.find((p) => p.id === id);
    try {
      await pb.collection("fh_proxies").delete(id);
      await fetchProxies();
      toast.success("Proxy deleted successfully");
      // Reload frp config if we know which server this proxy belonged to
      if (proxy?.serverId) {
        await apiPost("/api/frpc/reload", { id: proxy.serverId });
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to delete proxy");
    }
  };

  const toggleStatus = async (proxy: Proxy) => {
    const newStatus = proxy.status === "enabled" ? "disabled" : "enabled";
    // Optimistic update
    setProxies((prev) =>
      prev.map((p) => (p.id === proxy.id ? { ...p, status: newStatus } : p))
    );
    try {
      await pb.collection("fh_proxies").update(proxy.id, { status: newStatus });
      // Reload frp config so the change takes effect immediately
      await apiPost("/api/frpc/reload", { id: proxy.serverId });
    } catch (err) {
      // Rollback on failure
      setProxies((prev) =>
        prev.map((p) => (p.id === proxy.id ? { ...p, status: proxy.status } : p))
      );
      toast.error(err instanceof Error ? err.message : "Failed to update proxy status");
    }
  };

  const resyncProxy = async (proxy: Proxy) => {
    if (!proxy.integrationId) return;
    try {
      setResyncingId(proxy.integrationId);
      const res = await apiPost("/api/integrations/sync-dns", { id: proxy.integrationId });
      const data = await res.json().catch(() => null);
      if (!res.ok) {
        throw new Error(data?.error || t("proxy.publishResyncFailed"));
      }
      if (data?.conflicts > 0) {
        toast.warning(
          t("proxy.publishResyncConflicts", { count: data.conflicts })
        );
      } else {
        toast.success(t("proxy.publishResyncSuccess"));
      }
      await fetchPublishStatuses(proxies);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("proxy.publishResyncFailed"));
    } finally {
      setResyncingId(null);
    }
  };

  const stats = {
    total: totalItems,
    online: onlineCount,
    offline: totalItems - onlineCount,
  };

  const isEmpty = !loading && proxies.length === 0;

  return {
    proxies,
    loading,
    refreshing,
    isEmpty,
    deleteProxy,
    toggleStatus,
    page,
    setPage,
    totalPages,
    stats,
    search,
    setSearch,
    publishById,
    resyncingId,
    resyncProxy,
    refreshProxies: () => fetchProxies(true),
  };
}
