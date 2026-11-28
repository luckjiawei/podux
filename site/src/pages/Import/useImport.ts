import { useState, useCallback } from "react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { apiPost } from "../../lib/api";

export interface ImportServerInfo {
  name: string;
  serverAddr: string;
  serverPort: number;
  user: string;
  auth: Record<string, unknown>;
  log: Record<string, unknown>;
  transport: Record<string, unknown>;
  metadatas: Record<string, string>;
  isDuplicate: boolean;
  existingId: string;
}

export interface ImportProxyInfo {
  name: string;
  type: string;
  localIP: string;
  localPort: number;
  remotePort: number;
  subdomain: string;
  customDomains: string[];
  transport: Record<string, unknown>;
  isDuplicate: boolean;
  existingId: string;
}

export interface ImportPreview {
  server: ImportServerInfo;
  proxies: ImportProxyInfo[];
  warnings: string[];
}

export interface ProxySelection {
  name: string;
  import: boolean;
  overwrite: boolean;
}

export interface ImportResult {
  serverImported: boolean;
  serverId: string;
  proxiesImported: number;
  proxiesSkipped: number;
}

export type ImportSourceMode = "toml" | "link";
export type ImportStep = 1 | 2 | 3;

export function useImport() {
  const { t } = useTranslation();

  const [step, setStep] = useState<ImportStep>(1);
  const [sourceMode, setSourceModeState] = useState<ImportSourceMode>("toml");
  const [tomlContent, setTomlContentState] = useState("");
  const [linkContent, setLinkContentState] = useState("");
  const [preview, setPreview] = useState<ImportPreview | null>(null);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [serverName, setServerName] = useState("");
  const [importServer, setImportServer] = useState(true);
  const [overwriteServer, setOverwriteServer] = useState(false);
  const [proxySelections, setProxySelections] = useState<ProxySelection[]>([]);
  const [parsing, setParsing] = useState(false);
  const [importing, setImporting] = useState(false);
  const [parseError, setParseError] = useState<string | null>(null);
  const [result, setResult] = useState<ImportResult | null>(null);

  const clearStalePreview = useCallback(() => {
    setPreview(null);
    setWarnings([]);
    setParseError(null);
    setProxySelections([]);
    setServerName("");
  }, []);

  const setSourceMode = useCallback(
    (mode: ImportSourceMode) => {
      setSourceModeState(mode);
      clearStalePreview();
      setStep(1);
    },
    [clearStalePreview],
  );

  const setTomlContent = useCallback(
    (value: string) => {
      setTomlContentState(value);
      clearStalePreview();
    },
    [clearStalePreview],
  );

  const setLinkContent = useCallback(
    (value: string) => {
      setLinkContentState(value);
      clearStalePreview();
    },
    [clearStalePreview],
  );

  const handleFileUpload = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      const file = e.target.files?.[0];
      if (!file) return;
      const reader = new FileReader();
      reader.onload = (event) => {
        const content = event.target?.result as string;
        if (typeof content === "string") {
          setSourceModeState("toml");
          setTomlContentState(content);
          clearStalePreview();
        }
      };
      reader.readAsText(file);
      e.target.value = "";
    },
    [clearStalePreview],
  );

  const handleParse = useCallback(async () => {
    const content = sourceMode === "link" ? linkContent : tomlContent;
    if (!content.trim()) {
      setParseError(
        sourceMode === "link" ? t("import.errorEmptyLink") : t("import.errorEmptyContent"),
      );
      return;
    }
    setParsing(true);
    setParseError(null);
    try {
      const body =
        sourceMode === "link" ? { linkContent } : { tomlContent };
      const res = await apiPost("/api/import/preview", body);
      const data = await res.json();
      if (!res.ok) {
        setParseError(data.error || t("import.errorParseFailed"));
        return;
      }
      const nextPreview = data as ImportPreview;
      setPreview(nextPreview);
      setWarnings(nextPreview.warnings ?? []);
      // Initialize server name from preview
      setServerName(nextPreview.server.name);
      // Initialize proxy selections – import all by default
      const selections: ProxySelection[] = nextPreview.proxies.map((p) => ({
        name: p.name,
        import: true,
        overwrite: false,
      }));
      setProxySelections(selections);
      setStep(2);
    } catch {
      setParseError(t("import.errorParseFailed"));
    } finally {
      setParsing(false);
    }
  }, [sourceMode, linkContent, tomlContent, t]);

  const updateProxySelection = useCallback(
    (name: string, field: "import" | "overwrite", value: boolean) => {
      setProxySelections((prev) =>
        prev.map((s) => (s.name === name ? { ...s, [field]: value } : s))
      );
    },
    []
  );

  const selectAllProxies = useCallback((selected: boolean) => {
    setProxySelections((prev) => prev.map((s) => ({ ...s, import: selected })));
  }, []);

  const handleExecute = useCallback(async () => {
    if (!preview) return;
    setImporting(true);
    try {
      const source = sourceMode === "link" ? { linkContent } : { tomlContent };
      const res = await apiPost("/api/import/execute", {
        ...source,
        serverName,
        importServer,
        overwriteServer,
        proxies: proxySelections,
      });
      const data = await res.json();
      if (!res.ok) {
        toast.error(data.error || t("import.errorImportFailed"));
        return;
      }
      setResult(data.result as ImportResult);
      setStep(3);
      toast.success(t("import.importSuccess"));
    } catch {
      toast.error(t("import.errorImportFailed"));
    } finally {
      setImporting(false);
    }
  }, [
    preview,
    sourceMode,
    linkContent,
    tomlContent,
    serverName,
    importServer,
    overwriteServer,
    proxySelections,
    t,
  ]);

  const handleReset = useCallback(() => {
    setStep(1);
    setSourceModeState("toml");
    setTomlContentState("");
    setLinkContentState("");
    setPreview(null);
    setWarnings([]);
    setServerName("");
    setImportServer(true);
    setOverwriteServer(false);
    setProxySelections([]);
    setParseError(null);
    setResult(null);
  }, []);

  const goBack = useCallback(() => {
    setStep((prev) => (prev > 1 ? ((prev - 1) as ImportStep) : prev));
  }, []);

  // Derived: count selected proxies
  const selectedProxiesCount = proxySelections.filter((s) => s.import).length;

  return {
    step,
    sourceMode,
    setSourceMode,
    tomlContent,
    setTomlContent,
    linkContent,
    setLinkContent,
    preview,
    warnings,
    serverName,
    setServerName,
    importServer,
    setImportServer,
    overwriteServer,
    setOverwriteServer,
    proxySelections,
    parsing,
    importing,
    parseError,
    result,
    selectedProxiesCount,
    handleFileUpload,
    handleParse,
    updateProxySelection,
    selectAllProxies,
    handleExecute,
    handleReset,
    goBack,
  };
}
