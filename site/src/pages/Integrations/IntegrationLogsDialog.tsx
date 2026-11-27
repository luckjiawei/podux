import { useEffect, useRef, useState } from "react";
import { Box, Button, Dialog, Flex, Text } from "@radix-ui/themes";
import { Icon } from "@iconify/react";
import { useTranslation } from "react-i18next";
import pb from "../../lib/pocketbase";

interface IntegrationLogsDialogProps {
  integrationId: string | null;
  integrationName?: string;
  open: boolean;
  onClose: () => void;
}

const MAX_LOGS = 1000;

export function IntegrationLogsDialog({
  integrationId,
  integrationName,
  open,
  onClose,
}: IntegrationLogsDialogProps) {
  const { t } = useTranslation();
  const [logs, setLogs] = useState<string[]>([]);
  const containerRef = useRef<HTMLDivElement>(null);

  // Connect the SSE stream as soon as the dialog opens, and close it on exit.
  useEffect(() => {
    if (!open || !integrationId) return;

    setLogs([]);
    const token = pb.authStore.token;
    const es = new EventSource(
      `/api/cloudflare/logs/stream?id=${integrationId}&token=${token}`
    );

    es.onmessage = (event) => {
      setLogs((prev) => {
        const next = [...prev, event.data];
        return next.length > MAX_LOGS ? next.slice(next.length - MAX_LOGS) : next;
      });
    };

    es.onerror = () => {
      es.close();
    };

    return () => {
      es.close();
    };
  }, [open, integrationId]);

  // Auto-scroll to the newest line.
  useEffect(() => {
    if (containerRef.current) {
      containerRef.current.scrollTop = containerRef.current.scrollHeight;
    }
  }, [logs]);

  return (
    <Dialog.Root
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <Dialog.Content maxWidth="860px">
        <Flex justify="between" align="center" mb="3">
          <Dialog.Title>
            {t("integration.logsTitle")}
            {integrationName ? ` — ${integrationName}` : ""}
          </Dialog.Title>
          <Button size="1" variant="soft" onClick={() => setLogs([])} disabled={logs.length === 0}>
            <Icon icon="lucide:trash-2" width="14" height="14" />
            {t("integration.clearLogs")}
          </Button>
        </Flex>

        <Box
          ref={containerRef}
          style={{
            backgroundColor: "var(--gray-2)",
            borderRadius: "var(--radius-3)",
            padding: "1rem",
            fontFamily: "monospace",
            fontSize: "0.85rem",
            height: "420px",
            overflowY: "auto",
            whiteSpace: "pre-wrap",
            wordBreak: "break-all",
          }}
        >
          {logs.length > 0 ? (
            logs.map((line, index) => (
              <div key={index} style={{ marginBottom: "4px" }}>
                <Text color="gray">{line}</Text>
              </div>
            ))
          ) : (
            <Text color="gray" style={{ fontStyle: "italic" }}>
              {t("integration.noLogs")}
            </Text>
          )}
        </Box>

        <Flex justify="end" mt="3">
          <Dialog.Close>
            <Button variant="soft" color="gray">
              {t("common.close")}
            </Button>
          </Dialog.Close>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  );
}
