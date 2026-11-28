import { Tabs } from "@radix-ui/themes";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { PageHeader } from "../../components/PageHeader";
import { ServerFormPage } from "./ServerFormPage";
import { ImportPage } from "../Import";

export function CreateServerPage() {
  const { t } = useTranslation();
  const [params, setParams] = useSearchParams();
  const requested = params.get("mode");
  const mode = requested === "toml" || requested === "link" ? requested : "manual";

  return (
    <div className="flex flex-1 min-h-0 flex-col gap-5">
      <PageHeader title={t("server.createTitle")} description={t("server.createDescription")} />
      <Tabs.Root value={mode} onValueChange={(value) => setParams({ mode: value })}>
        <Tabs.List aria-label={t("server.createMethod")}>
          <Tabs.Trigger value="manual">{t("server.createManual")}</Tabs.Trigger>
          <Tabs.Trigger value="toml">{t("server.createToml")}</Tabs.Trigger>
          <Tabs.Trigger value="link">{t("server.createLink")}</Tabs.Trigger>
        </Tabs.List>
      </Tabs.Root>
      {/* Remount the entire workflow on mode changes, including browser history.
          Inputs, preview and completion state belong to one mode only. */}
      {mode === "manual" ? <ServerFormPage key={mode} embedded /> : <ImportPage key={mode} mode={mode} />}
    </div>
  );
}
