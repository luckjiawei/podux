import { Icon } from "@iconify/react";
import frpLogo from "../../assets/frp.svg";
import { Badge, Button, Card, Flex, Table, Text, TextField, AlertDialog, Popover } from "@radix-ui/themes";
import { useState, useEffect } from "react";
import { Link, useNavigate } from "react-router-dom";
import { motion } from "framer-motion";
import { EmptyState } from "../../components/EmptyState";
import { type Proxy } from "./useProxies";
import { type PublishState, type PublishStatusItem, summarizePublish } from "../../lib/publishStatus";
import { PageHeader } from "../../components/PageHeader";
import { StatCard } from "../../components/StatCard";
import { useTranslation } from "react-i18next";

const PUBLISH_COLOR: Record<PublishState, "green" | "amber" | "red" | "gray"> = {
  ok: "green",
  "ingress-missing": "amber",
  "dns-missing": "amber",
  error: "red",
  unknown: "gray",
};

const PUBLISH_ICON: Record<PublishState, string> = {
  ok: "lucide:check-circle",
  "ingress-missing": "lucide:route-off",
  "dns-missing": "lucide:cloud-off",
  error: "lucide:alert-triangle",
  unknown: "lucide:help-circle",
};

function dnsStateLabel(state: PublishStatusItem["dnsState"]): string {
  switch (state) {
    case "ok":
      return "proxy.dnsStateOk";
    case "missing":
      return "proxy.dnsStateMissing";
    case "mismatch":
      return "proxy.dnsStateMismatch";
    case "not-proxied":
      return "proxy.dnsStateNotProxied";
    default:
      return "proxy.dnsStateUnknown";
  }
}

function PublishStatusCell({
  proxy,
  items,
  resyncing,
  onResync,
}: {
  proxy: Proxy;
  items?: PublishStatusItem[];
  resyncing: boolean;
  onResync: (proxy: Proxy) => void;
}) {
  const { t } = useTranslation();
  const state = summarizePublish(items);
  const labelKey: Record<PublishState, string> = {
    ok: "proxy.publishOk",
    "ingress-missing": "proxy.publishIngressMissing",
    "dns-missing": "proxy.publishDnsMissing",
    error: "proxy.publishError",
    unknown: "proxy.publishUnknown",
  };
  const errorKind = items?.find((item) => item.errorKind)?.errorKind;
  const hint =
    state === "ok"
      ? t("proxy.publishHintOk")
      : errorKind === "permission"
        ? t("proxy.publishHintPermission")
        : errorKind === "zone"
          ? t("proxy.publishHintZone")
          : errorKind
            ? t("proxy.publishHintError")
            : state === "ingress-missing"
              ? t("proxy.publishHintIngress")
              : state === "dns-missing"
                ? t("proxy.publishHintDns")
                : t("proxy.publishHintPending");

  return (
    <Popover.Root>
      <Popover.Trigger>
        <button
          style={{
            background: "none",
            border: "none",
            padding: 0,
            cursor: "pointer",
          }}
          title={t("proxy.publishClickForDetail")}
        >
          <Badge color={PUBLISH_COLOR[state]} variant="soft">
            {resyncing ? (
              <Icon icon="lucide:loader-2" width="12" height="12" className="animate-spin" />
            ) : (
              <Icon icon={PUBLISH_ICON[state]} width="12" height="12" />
            )}
            {t(labelKey[state])}
          </Badge>
        </button>
      </Popover.Trigger>
      <Popover.Content width="380px" style={{ maxHeight: "60vh", overflowY: "auto" }}>
        <Flex direction="column" gap="3">
          <Flex justify="between" align="center" gap="2">
            <Text size="2" weight="bold">
              {t("proxy.publishDetailTitle")}
            </Text>
            <Badge color={PUBLISH_COLOR[state]} variant="soft">
              {t(labelKey[state])}
            </Badge>
          </Flex>

          <Text size="1" color="gray">
            {hint}
          </Text>

          {items && items.length > 0 ? (
            <Flex direction="column" gap="2">
              {items.map((item) => (
                <Card key={`${item.proxyId}-${item.hostname}`} variant="surface">
                  <Flex direction="column" gap="1">
                    <Text size="2" weight="medium" style={{ wordBreak: "break-all" }}>
                      {item.hostname}
                    </Text>
                    <Text size="1" color={item.ingressState === "ok" ? "gray" : "amber"}>
                      {t("proxy.publishIngress")}:{" "}
                      {item.ingressState === "ok"
                        ? t("proxy.ingressStateOk")
                        : item.ingressState === "missing"
                          ? t("proxy.ingressStateMissing")
                          : t("proxy.ingressStateUnknown")}
                    </Text>
                    <Text size="1" color={item.dnsState === "ok" ? "gray" : "amber"}>
                      {t("proxy.publishDns")}: {t(dnsStateLabel(item.dnsState))}
                    </Text>
                    {(item.dnsState === "mismatch" || item.dnsState === "not-proxied") &&
                      item.actualTarget && (
                        <Text size="1" color="gray" style={{ wordBreak: "break-all" }}>
                          {t("proxy.publishActualTarget", { target: item.actualTarget })}
                        </Text>
                      )}
                    {item.expectedTarget && (
                      <Text size="1" color="gray" style={{ wordBreak: "break-all" }}>
                        {t("proxy.publishExpectedTarget", { target: item.expectedTarget })}
                      </Text>
                    )}
                    {item.error && (
                      <Text size="1" color="red" style={{ wordBreak: "break-all" }}>
                        {item.error}
                      </Text>
                    )}
                  </Flex>
                </Card>
              ))}
            </Flex>
          ) : (
            <Text size="1" color="gray">
              {t("proxy.publishNoHostnames")}
            </Text>
          )}

          {state !== "ok" && proxy.integrationId && (
            <Button
              size="2"
              variant="soft"
              onClick={() => onResync(proxy)}
              disabled={resyncing}
            >
              <Icon
                icon="lucide:refresh-cw"
                width="14"
                height="14"
                className={resyncing ? "animate-spin" : ""}
              />
              {resyncing ? t("proxy.publishResyncing") : t("proxy.publishResync")}
            </Button>
          )}

          {items && items.length > 0 && (
            <Text size="1" color="gray">
              {t("proxy.publishCheckedAt", {
                time: new Date(items[0].checkedAt).toLocaleTimeString(),
              })}
            </Text>
          )}
        </Flex>
      </Popover.Content>
    </Popover.Root>
  );
}

interface ProxiesViewProps {
  proxies: Proxy[];
  loading: boolean;
  refreshing: boolean;
  stats: {
    total: number;
    online: number;
    offline: number;
  };
  onDeleteProxy: (id: string) => Promise<void>;
  onToggleStatus: (proxy: Proxy) => Promise<void>;
  refreshProxies: () => void;
  page: number;
  setPage: (page: number) => void;
  totalPages: number;
  search: string;
  setSearch: (value: string) => void;
  publishById: Record<string, PublishStatusItem[]>;
  resyncingId: string | null;
  onResyncProxy: (proxy: Proxy) => void;
}

export function ProxiesView({
  proxies,
  loading: _loading,
  refreshing,
  stats,
  onDeleteProxy,
  onToggleStatus,
  refreshProxies,
  page,
  setPage,
  totalPages,
  search,
  setSearch,
  publishById,
  resyncingId,
  onResyncProxy,
}: ProxiesViewProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [deleteId, setDeleteId] = useState<string | null>(null);
  const [mounted, setMounted] = useState(false);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [togglingId, setTogglingId] = useState<string | null>(null);

  const handleCopy = (text: string, id: string) => {
    const done = () => {
      setCopiedId(id);
      setTimeout(() => setCopiedId(null), 1500);
    };
    if (navigator.clipboard) {
      navigator.clipboard.writeText(text).then(done);
    } else {
      const el = document.createElement("textarea");
      el.value = text;
      el.style.position = "fixed";
      el.style.opacity = "0";
      document.body.appendChild(el);
      el.select();
      document.execCommand("copy");
      document.body.removeChild(el);
      done();
    }
  };

  useEffect(() => {
    const timer = setTimeout(() => setMounted(true), 100);
    return () => clearTimeout(timer);
  }, []);

  return (
    <>
      <Flex direction="column" gap="5" className="flex flex-1 flex-col">
        {/* Header */}
        <PageHeader
          title={t("proxy.title")}
          description={t("proxy.manageProxies")}
          visible={mounted}
        />

        {/* Stats Cards */}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <motion.div
            initial={{ opacity: 0, y: 20 }}
            animate={mounted ? { opacity: 1, y: 0 } : { opacity: 0, y: 20 }}
            transition={{ duration: 0.5, delay: 0.1, ease: "easeOut" }}
          >
            <StatCard
              title={t("proxy.totalProxies")}
              value={stats.total}
              color="gray"
              icon={<Icon icon="lucide:network" width="32" height="32" color="var(--gray-11)" />}
            />
          </motion.div>
          <motion.div
            initial={{ opacity: 0, y: 20 }}
            animate={mounted ? { opacity: 1, y: 0 } : { opacity: 0, y: 20 }}
            transition={{ duration: 0.5, delay: 0.2, ease: "easeOut" }}
          >
            <StatCard
              title={t("proxy.online")}
              value={<span className="text-[#30A46C]">{stats.online}</span>}
              color="green"
              icon={
                <Icon icon="lucide:check-circle" width="32" height="32" color="var(--green-11)" />
              }
            />
          </motion.div>
          <motion.div
            initial={{ opacity: 0, y: 20 }}
            animate={mounted ? { opacity: 1, y: 0 } : { opacity: 0, y: 20 }}
            transition={{ duration: 0.5, delay: 0.3, ease: "easeOut" }}
          >
            <StatCard
              title={t("proxy.offline")}
              value={<span className="text-[#E5484D]">{stats.offline}</span>}
              color="red"
              icon={<Icon icon="lucide:x-circle" width="32" height="32" color="var(--red-11)" />}
            />
          </motion.div>
        </div>

        {/* Proxies Table */}
        <motion.div
          initial={{ opacity: 0, y: 20 }}
          animate={mounted ? { opacity: 1, y: 0 } : { opacity: 0, y: 20 }}
          transition={{ duration: 0.5, delay: 0.4, ease: "easeOut" }}
          className="flex flex-1 flex-col overflow-hidden"
        >
          <Card className="flex flex-1 flex-col">
            <Flex direction="column" gap="3" mb="4" p="2">
              <Flex justify="between" align="center" wrap="wrap" gap="2">
                <Text size="3" weight="bold">
                  {t("proxy.allProxies")}
                </Text>
                <Flex gap="2" wrap="wrap" align="center">
                  <TextField.Root
                    size="2"
                    placeholder={t("proxy.searchProxies")}
                    className="min-w-32 flex-1"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                  >
                    <TextField.Slot>
                      <Icon icon="lucide:search" width="16" height="16" />
                    </TextField.Slot>
                    {search && (
                      <TextField.Slot
                        pr="2"
                        onClick={() => setSearch("")}
                        style={{ cursor: "pointer" }}
                      >
                        <Icon icon="lucide:x" width="16" height="16" />
                      </TextField.Slot>
                    )}
                  </TextField.Root>
                  <Button variant="soft" onClick={refreshProxies} disabled={refreshing}>
                    <Icon
                      icon="lucide:refresh-cw"
                      width="14"
                      height="14"
                      className={refreshing ? "animate-spin" : ""}
                    />
                    {t("proxy.refresh")}
                  </Button>
                  <Button variant="soft" color="gray" onClick={() => navigate("/import")}>
                    <Icon icon="lucide:file-input" width="16" height="16" />
                    {t("nav.import")}
                  </Button>
                  <Button onClick={() => navigate("/proxies/new")}>
                    <Icon icon="lucide:plus" width="16" height="16" />
                    {t("proxy.addProxy")}
                  </Button>
                </Flex>
              </Flex>
            </Flex>

            {proxies.length === 0 ? (
              <EmptyState
                title={t("proxy.noProxies")}
                description={t("proxy.addFirstProxy")}
                actionText={t("proxy.createYourFirstProxy")}
                onAction={() => navigate("/proxies/new")}
              />
            ) : (
              <>
              <div className="overflow-x-auto">
                <Table.Root>
                  <Table.Header>
                    <Table.Row>
                      <Table.ColumnHeaderCell>{t("common.name")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("common.type")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.tunnel")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.server")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.localIP")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.localPort")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.remotePortOrDomain")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.bootStatus")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("proxy.publishStatus")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("common.status")}</Table.ColumnHeaderCell>
                      <Table.ColumnHeaderCell>{t("common.actions")}</Table.ColumnHeaderCell>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {proxies.map((proxy) => (

                      <Table.Row key={proxy.id}>
                        <Table.Cell>
                          <Text weight="medium">{proxy.name || <Text color="gray">-</Text>}</Text>
                        </Table.Cell>
                        <Table.Cell>
                          <Badge variant="surface">{proxy.proxyType?.toUpperCase()}</Badge>
                        </Table.Cell>
                        <Table.Cell>
                          {proxy.tunnelType === "cloudflare" ? (
                            <Badge variant="surface" color="orange">
                              <Icon icon="simple-icons:cloudflare" width="10" height="10" />
                              Cloudflare
                            </Badge>
                          ) : proxy.tunnelType === "frp" ? (
                            <Badge variant="surface" color="blue">
                              <img src={frpLogo} alt="frp" width="10" height="10" style={{ display: "inline-block" }} />
                              FRP
                            </Badge>
                          ) : (
                            <Text color="gray">-</Text>
                          )}
                        </Table.Cell>
                        <Table.Cell>
                          {(proxy as { expand?: { serverId?: { serverName?: string } } }).expand?.serverId ? (
                            <Link
                              to={`/servers/${proxy.serverId}`}
                              style={{ textDecoration: "none" }}
                            >
                              <Text size="2" color="blue" style={{ cursor: "pointer" }}>
                                {(proxy as { expand?: { serverId?: { serverName?: string } } }).expand!.serverId!.serverName}
                              </Text>
                            </Link>
                          ) : (
                            <Text size="2" color="gray">-</Text>
                          )}
                        </Table.Cell>
                        <Table.Cell>
                          {(() => {
                            const ip = proxy.localIP || "127.0.0.1";
                            const copyKey = `${proxy.id}-localIP`;
                            const isCopied = copiedId === copyKey;
                            return (
                              <Flex
                                align="center"
                                gap="1"
                                style={{ cursor: "pointer" }}
                                onClick={() => handleCopy(ip, copyKey)}
                                title={isCopied ? t("common.copied") : t("common.clickToCopy")}
                              >
                                <Text size="2" color="gray">{ip}</Text>
                                <Icon
                                  icon={isCopied ? "lucide:check" : "lucide:copy"}
                                  width="12"
                                  height="12"
                                  color={isCopied ? "var(--green-9)" : "var(--gray-8)"}
                                />
                              </Flex>
                            );
                          })()}
                        </Table.Cell>
                        <Table.Cell>
                          {proxy.localPort ? (() => {
                            const copyKey = `${proxy.id}-localPort`;
                            const isCopied = copiedId === copyKey;
                            return (
                              <Flex
                                align="center"
                                gap="1"
                                style={{ cursor: "pointer" }}
                                onClick={() => handleCopy(String(proxy.localPort), copyKey)}
                                title={isCopied ? t("common.copied") : t("common.clickToCopy")}
                              >
                                <Text size="2">{proxy.localPort}</Text>
                                <Icon
                                  icon={isCopied ? "lucide:check" : "lucide:copy"}
                                  width="12"
                                  height="12"
                                  color={isCopied ? "var(--green-9)" : "var(--gray-8)"}
                                />
                              </Flex>
                            );
                          })() : <Text size="2" color="gray">-</Text>}
                        </Table.Cell>
                        <Table.Cell>
                          {(() => {
                            if (proxy.proxyType === "http" || proxy.proxyType === "https") {
                              const serverAddr =
                                (proxy as { expand?: { serverId?: { serverAddr?: string } } }).expand?.serverId?.serverAddr || "";
                              const items: string[] = [];
                              if (proxy.subdomain) items.push(`${proxy.subdomain}.${serverAddr}`);
                              if (proxy.customDomains && proxy.customDomains.length > 0)
                                items.push(...proxy.customDomains);
                              if (items.length === 0)
                                return <Text size="2" color="gray">-</Text>;
                              return (
                                <Flex direction="column" gap="1">
                                  {items.map((domain, i) => {
                                    const copyKey = `${proxy.id}-domain-${i}`;
                                    const isCopied = copiedId === copyKey;
                                    return (
                                      <Flex
                                        key={i}
                                        align="center"
                                        gap="1"
                                        style={{ cursor: "pointer" }}
                                        onClick={() => handleCopy(domain, copyKey)}
                                        title={isCopied ? t("common.copied") : t("common.clickToCopy")}
                                      >
                                        <Text size="2">{domain}</Text>
                                        <Icon
                                          icon={isCopied ? "lucide:check" : "lucide:copy"}
                                          width="12"
                                          height="12"
                                          color={isCopied ? "var(--green-9)" : "var(--gray-8)"}
                                        />
                                      </Flex>
                                    );
                                  })}
                                </Flex>
                              );
                            }
                            const displayText = proxy.remotePort ? String(proxy.remotePort) : "";
                            if (!displayText)
                              return <Text size="2" color="gray">-</Text>;
                            const copyKey = `${proxy.id}-port`;
                            const isCopied = copiedId === copyKey;
                            return (
                              <Flex
                                align="center"
                                gap="1"
                                style={{ cursor: "pointer" }}
                                onClick={() => handleCopy(displayText, copyKey)}
                                title={isCopied ? t("common.copied") : t("common.clickToCopy")}
                              >
                                <Text size="2">{displayText}</Text>
                                <Icon
                                  icon={isCopied ? "lucide:check" : "lucide:copy"}
                                  width="12"
                                  height="12"
                                  color={isCopied ? "var(--green-9)" : "var(--gray-8)"}
                                />
                              </Flex>
                            );
                          })()}
                        </Table.Cell>
                        <Table.Cell>
                          <Badge
                            radius="full"
                            color={proxy.bootStatus === "online" ? "green" : "red"}
                            className={`animate-status-appear ${
                              proxy.bootStatus === "online"
                                ? "animate-status-pulse"
                                : "animate-status-fade"
                            }`}
                          >
                            <span
                              className={`status-dot ${
                                proxy.bootStatus === "online" ? "status-dot-green" : "status-dot-red"
                              }`}
                            />
                            {proxy.bootStatus === "online" ? t("proxy.online") : t("proxy.offline")}
                          </Badge>
                        </Table.Cell>
                        <Table.Cell>
                          {proxy.tunnelType === "cloudflare" ? (
                            <PublishStatusCell
                              proxy={proxy}
                              items={publishById[proxy.id]}
                              resyncing={Boolean(proxy.integrationId) && resyncingId === proxy.integrationId}
                              onResync={onResyncProxy}
                            />
                          ) : (
                            <Text size="1" color="gray">-</Text>
                          )}
                        </Table.Cell>
                        <Table.Cell>
                          <button
                            onClick={async () => {
                              if (togglingId === proxy.id) return;
                              setTogglingId(proxy.id);
                              await onToggleStatus(proxy);
                              setTogglingId(null);
                            }}
                            disabled={togglingId === proxy.id}
                            style={{
                              cursor: togglingId === proxy.id ? "not-allowed" : "pointer",
                              background: "none",
                              border: "none",
                              padding: 0,
                              opacity: togglingId === proxy.id ? 0.6 : 1,
                              transition: "opacity 0.2s",
                            }}
                            title={proxy.status === "enabled" ? t("proxy.clickToDisable") : t("proxy.clickToEnable")}
                          >
                            <Badge color={proxy.status === "enabled" ? "green" : "gray"} style={{ cursor: "inherit" }}>
                              {togglingId === proxy.id ? (
                                <Icon icon="lucide:loader-2" width="12" height="12" className="animate-spin" />
                              ) : (
                                <Icon
                                  icon={proxy.status === "enabled" ? "lucide:power" : "lucide:power-off"}
                                  width="12"
                                  height="12"
                                />
                              )}
                              {proxy.status === "enabled" ? t("proxy.enabled") : t("proxy.disabled")}
                            </Badge>
                          </button>
                        </Table.Cell>
                        <Table.Cell>
                          <Flex gap="2">
                            <Button
                              size="1"
                              variant="soft"
                              onClick={() => navigate(`/proxies/${proxy.id}/edit`)}
                            >
                              <Icon icon="lucide:pencil" width="14" height="14" />
                              {t("common.edit")}
                            </Button>
                            <Button
                              size="1"
                              variant="soft"
                              color="red"
                              onClick={() => setDeleteId(proxy.id)}
                            >
                              <Icon icon="lucide:trash-2" width="14" height="14" />
                              {t("common.delete")}
                            </Button>
                          </Flex>
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Root>
              </div>
              {totalPages > 1 && (
                <Flex justify="between" align="center" pt="4" px="1">
                  <Text size="2" color="gray">
                    {page} / {totalPages}
                  </Text>
                  <Flex align="center" style={{ border: "1px solid var(--gray-6)", borderRadius: "var(--radius-3)", overflow: "hidden" }}>
                    <button
                      disabled={page === 1}
                      onClick={() => setPage(page - 1)}
                      style={{
                        padding: "6px 10px",
                        background: "none",
                        border: "none",
                        borderRight: "1px solid var(--gray-6)",
                        cursor: page === 1 ? "not-allowed" : "pointer",
                        opacity: page === 1 ? 0.4 : 1,
                        display: "flex",
                        alignItems: "center",
                      }}
                    >
                      <Icon icon="lucide:chevron-left" width="14" height="14" />
                    </button>
                    {Array.from({ length: totalPages }, (_, i) => i + 1).map((p) => (
                      <button
                        key={p}
                        onClick={() => setPage(p)}
                        style={{
                          padding: "6px 12px",
                          background: p === page ? "var(--accent-9)" : "none",
                          color: p === page ? "white" : "inherit",
                          border: "none",
                          borderRight: p === totalPages ? "none" : "1px solid var(--gray-6)",
                          cursor: "pointer",
                          fontSize: "var(--font-size-2)",
                          fontWeight: p === page ? 600 : 400,
                        }}
                      >
                        {p}
                      </button>
                    ))}
                    <button
                      disabled={page === totalPages}
                      onClick={() => setPage(page + 1)}
                      style={{
                        padding: "6px 10px",
                        background: "none",
                        border: "none",
                        borderLeft: "1px solid var(--gray-6)",
                        cursor: page === totalPages ? "not-allowed" : "pointer",
                        opacity: page === totalPages ? 0.4 : 1,
                        display: "flex",
                        alignItems: "center",
                      }}
                    >
                      <Icon icon="lucide:chevron-right" width="14" height="14" />
                    </button>
                  </Flex>
                </Flex>
              )}
              </>
            )}
          </Card>
        </motion.div>
      </Flex>

      <AlertDialog.Root open={!!deleteId} onOpenChange={() => setDeleteId(null)}>
        <AlertDialog.Content maxWidth="450px">
          <AlertDialog.Title>{t("proxy.confirmDeletion")}</AlertDialog.Title>
          <AlertDialog.Description size="2">
            {t("proxy.deleteConfirmMessage")}
          </AlertDialog.Description>
          <Flex gap="3" mt="4" justify="end">
            <AlertDialog.Cancel>
              <Button variant="soft" color="gray">
                <Icon icon="lucide:x" width="16" height="16" />
                {t("common.cancel")}
              </Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action>
              <Button
                variant="solid"
                color="red"
                onClick={() => {
                  if (deleteId) {
                    onDeleteProxy(deleteId);
                    setDeleteId(null);
                  }
                }}
              >
                <Icon icon="lucide:trash-2" width="16" height="16" />
                {t("common.delete")}
              </Button>
            </AlertDialog.Action>
          </Flex>
        </AlertDialog.Content>
      </AlertDialog.Root>
    </>
  );
}
