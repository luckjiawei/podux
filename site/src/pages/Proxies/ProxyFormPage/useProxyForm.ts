import { useState, useEffect } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import pb from "../../../lib/pocketbase";
import { apiGet, apiPost } from "../../../lib/api";
import { toast } from "sonner";
import { REGEX } from "../../../lib/regex";

export interface IntegrationOption {
  id: string;
  name: string;
  integrationsType: string;
  status: string;
}

export interface ProxyFormData {
  proxyBackend: "frp" | "cloudflare";
  serverId: string;
  integrationId: string;
  name: string;
  type: "tcp" | "udp" | "http" | "https" | "tcpmux" | "stcp" | "sudp" | "xtcp";
  localIp: string;
  localPort: string;
  remotePort: string;
  customDomains: string[];
  subdomain: string;
  encryption: boolean;
  compression: boolean;
  description: string;
  pluginEnabled: boolean;
  pluginType: "socks5";
  pluginUsername: string;
  pluginPassword: string;
}

const DEFAULT_FORM: ProxyFormData = {
  proxyBackend: "frp",
  serverId: "",
  integrationId: "",
  name: "",
  type: "tcp",
  localIp: "127.0.0.1",
  localPort: "",
  remotePort: "",
  customDomains: [],
  subdomain: "",
  encryption: false,
  compression: false,
  description: "",
  pluginEnabled: false,
  pluginType: "socks5",
  pluginUsername: "",
  pluginPassword: "",
};

export interface ServerOption {
  id: string;
  serverName: string;
  bootStatus: string;
  networkStatus?: {
    latency: number;
    reachable: boolean;
  };
}

export function useProxyForm() {
  const navigate = useNavigate();
  const { id } = useParams<{ id: string }>();
  const isEditing = !!id;
  const { t } = useTranslation();

  const [formData, setFormData] = useState<ProxyFormData>(DEFAULT_FORM);
  const [servers, setServers] = useState<ServerOption[]>([]);
  const [integrations, setIntegrations] = useState<IntegrationOption[]>([]);
  const [loadingServers, setLoadingServers] = useState(false);
  const [loadingIntegrations, setLoadingIntegrations] = useState(false);
  const [loadingProxy, setLoadingProxy] = useState(isEditing);
  const [submitting, setSubmitting] = useState(false);
  const [errors, setErrors] = useState<Partial<Record<keyof ProxyFormData, string>>>({});

  useEffect(() => {
    const fetchServers = async () => {
      try {
        setLoadingServers(true);
        const res = await apiGet("/api/servers/options");
        if (!res.ok) throw new Error("Failed to fetch servers");
        const list: ServerOption[] = await res.json();
        setServers(list);
        if (list.length > 0 && !isEditing) {
          setFormData((prev) => ({ ...prev, serverId: list[0].id }));
        }
      } catch (err) {
        console.error("Failed to fetch servers:", err);
        toast.error("Failed to fetch servers");
      } finally {
        setLoadingServers(false);
      }
    };
    fetchServers();
  }, [isEditing]);

  useEffect(() => {
    const fetchIntegrations = async () => {
      try {
        setLoadingIntegrations(true);
        const res = await apiGet("/api/integrations/options");
        if (!res.ok) throw new Error("Failed to fetch integrations");
        const list: IntegrationOption[] = await res.json();
        setIntegrations(list);
      } catch (err) {
        console.error("Failed to fetch integrations:", err);
      } finally {
        setLoadingIntegrations(false);
      }
    };
    fetchIntegrations();
  }, []);

  useEffect(() => {
    if (!id) return;
    const fetchProxy = async () => {
      try {
        setLoadingProxy(true);
        const record = await pb.collection("fh_proxies").getOne(id, { expand: "tunnelId" });
        const plugin = record.plugin as Record<string, string> | null | undefined;
        const tunnel = (record as any).expand?.tunnelId as { type?: string; integrationId?: string; serverId?: string } | undefined;
        const proxyBackend: ProxyFormData["proxyBackend"] = tunnel?.type === "cloudflare" ? "cloudflare" : "frp";
        setFormData({
          proxyBackend,
          serverId: tunnel?.serverId || (record.serverId as string) || "",
          integrationId: tunnel?.integrationId || "",
          name: (record.name as string) || "",
          // Cloudflare proxies are always HTTP(S); a legacy record may still say
          // tcp, so normalise it in the form. Saving fixes the stored value.
          type: proxyBackend === "cloudflare" ? "http" : (record.proxyType as ProxyFormData["type"]),
          localIp: (record.localIP as string) || "127.0.0.1",
          localPort: String(record.localPort || ""),
          remotePort: String(record.remotePort || ""),
          subdomain: (record.subdomain as string) || "",
          customDomains: (record.customDomains as string[] | undefined) || [],
          encryption: (record.transport as Record<string, boolean> | undefined)?.use_encryption || false,
          compression: (record.transport as Record<string, boolean> | undefined)?.use_compression || false,
          description: (record.description as string) || "",
          pluginEnabled: !!plugin?.type,
          pluginType: (plugin?.type as ProxyFormData["pluginType"]) || "socks5",
          pluginUsername: plugin?.username || "",
          pluginPassword: plugin?.password || "",
        });
      } catch {
        toast.error("Failed to load proxy");
        navigate("/proxies");
      } finally {
        setLoadingProxy(false);
      }
    };
    fetchProxy();
  }, [id, navigate]);

  const validateField = (field: keyof ProxyFormData, value: string) => {
    let error = "";
    if (value) {
      switch (field) {
        case "name":
          if (!REGEX.PROXY_NAME.test(value)) error = t("proxy.errorInvalidName");
          break;
        case "localIp":
          if (!REGEX.IP_OR_HOSTNAME.test(value)) error = t("proxy.errorInvalidIP");
          break;
        case "localPort":
        case "remotePort":
          if (!REGEX.PORT.test(value)) error = t("proxy.errorInvalidPort");
          break;
      }
    }
    setErrors((prev) => ({ ...prev, [field]: error }));
  };

  const handleChange = (field: keyof ProxyFormData, value: string | boolean | string[]) => {
    setFormData((prev) => {
      const next = { ...prev, [field]: value };
      if (field === "proxyBackend" && value === "cloudflare") {
        // The protocol selector is hidden for Cloudflare; keep the stored value
        // consistent with what the form can actually configure.
        next.type = "http";
      }
      if (field === "type" && value !== "tcp" && prev.pluginEnabled && prev.pluginType === "socks5") {
        next.pluginEnabled = false;
      }
      return next;
    });
    if (typeof value === "string") validateField(field, value);
    if (Array.isArray(value) && field === "customDomains") {
      setErrors((prev) => ({ ...prev, customDomains: undefined }));
    }
  };

  const validate = (data: ProxyFormData): boolean => {
    const isCloudflare = data.proxyBackend === "cloudflare";
    const isHttp = data.type === "http" || data.type === "https";
    const isSocks5 = data.pluginEnabled && data.pluginType === "socks5";
    const newErrors: Partial<Record<keyof ProxyFormData, string>> = {};

    if (!data.name) newErrors.name = t("proxy.errorRequired");
    else if (!REGEX.PROXY_NAME.test(data.name)) newErrors.name = t("proxy.errorInvalidName");

    if (isCloudflare) {
      if (!data.integrationId) newErrors.integrationId = t("proxy.errorRequired");
      if (!data.localIp) newErrors.localIp = t("proxy.errorRequired");
      else if (!REGEX.IP_OR_HOSTNAME.test(data.localIp)) newErrors.localIp = t("proxy.errorInvalidIP");
      if (!data.localPort) newErrors.localPort = t("proxy.errorRequired");
      else if (!REGEX.PORT.test(data.localPort)) newErrors.localPort = t("proxy.errorInvalidPort");
      if (data.customDomains.length === 0 || data.customDomains.every((d) => !d.trim())) {
        newErrors.customDomains = t("proxy.errorHostnameRequired");
      }
    } else {
      if (!data.serverId) newErrors.serverId = t("proxy.errorRequired");

      if (!isSocks5) {
        if (!data.localIp) newErrors.localIp = t("proxy.errorRequired");
        else if (!REGEX.IP_OR_HOSTNAME.test(data.localIp)) newErrors.localIp = t("proxy.errorInvalidIP");

        if (!data.localPort) newErrors.localPort = t("proxy.errorRequired");
        else if (!REGEX.PORT.test(data.localPort)) newErrors.localPort = t("proxy.errorInvalidPort");
      }

      if (!isHttp && !isSocks5) {
        if (!data.remotePort) newErrors.remotePort = t("proxy.errorRequired");
        else if (!REGEX.PORT.test(data.remotePort)) newErrors.remotePort = t("proxy.errorInvalidPort");
      }

      if (isHttp && !data.subdomain && data.customDomains.length === 0) {
        newErrors.subdomain = t("proxy.errorSubdomainRequired");
      }
    }

    setErrors(newErrors);
    return Object.keys(newErrors).length === 0;
  };

  const handleSubmit = async () => {
    if (!validate(formData)) return;

    const plugin = formData.pluginEnabled
      ? {
        type: formData.pluginType,
        ...(formData.pluginUsername ? { username: formData.pluginUsername } : {}),
        ...(formData.pluginPassword ? { password: formData.pluginPassword } : {}),
      }
      : null;

    const isCloudflare = formData.proxyBackend === "cloudflare";

    try {
      setSubmitting(true);

      let tunnelId = "";
      if (isCloudflare) {
        const res = await apiPost("/api/integrations/ensure-tunnel", { integrationId: formData.integrationId });
        if (!res.ok) throw new Error("Failed to resolve Cloudflare tunnel");
        const data = await res.json();
        tunnelId = data.tunnelId;
      }

      const payload: Record<string, unknown> = {
        // th_tunnels.type is the source of truth for the backend; this field
        // mirrors it so records stay self-describing and legacy reports work.
        type: isCloudflare ? "cloudflare" : "frp",
        // Cloudflare public hostnames are HTTP(S) only. The protocol selector
        // is hidden for that backend, so pin the value instead of letting the
        // form's "tcp" default leak into the record.
        proxyType: isCloudflare ? "http" : formData.type,
        name: formData.name,
        localIP: formData.localIp,
        localPort: formData.localPort,
        customDomains: formData.customDomains,
        subdomain: formData.subdomain,
        description: formData.description,
        status: "enabled",
      };

      if (isCloudflare) {
        payload.tunnelId = tunnelId;
        payload.remotePort = "";
        payload.transport = null;
        payload.plugin = null;
      } else {
        payload.serverId = formData.serverId;
        payload.remotePort = formData.remotePort;
        payload.transport = { use_encryption: formData.encryption, use_compression: formData.compression };
        payload.plugin = plugin;
      }

      if (isEditing) {
        await pb.collection("fh_proxies").update(id!, payload);
        toast.success("Proxy updated successfully");
      } else {
        await pb.collection("fh_proxies").create({ bootStatus: "offline", ...payload });
        toast.success("Proxy created successfully");
      }
      navigate("/proxies");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save proxy");
    } finally {
      setSubmitting(false);
    }
  };

  const isHttpType = formData.type === "http" || formData.type === "https";
  const isSocks5Plugin = formData.pluginEnabled && formData.pluginType === "socks5";
  const isCloudflare = formData.proxyBackend === "cloudflare";

  return {
    isEditing,
    formData,
    servers,
    integrations,
    loadingServers,
    loadingIntegrations,
    loadingProxy,
    submitting,
    errors,
    isHttpType,
    isSocks5Plugin,
    isCloudflare,
    handleChange,
    handleSubmit,
    navigate,
  };
}
