import { Box, Button, Flex, Text } from "@radix-ui/themes";
import { Icon } from "@iconify/react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { PageHeader } from "../../components/PageHeader";
import { WizardSteps } from "../../components/WizardSteps";
import { ServerFormPage } from "./ServerFormPage";
import { ImportPage } from "../Import";

type CreateMode = "manual" | "toml" | "link";

const CREATE_MODES: CreateMode[] = ["manual", "toml", "link"];

export function CreateServerPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const requested = params.get("mode");
  const mode = CREATE_MODES.includes(requested as CreateMode) ? (requested as CreateMode) : null;

  const methods = [
    {
      mode: "manual" as const,
      title: t("server.createManual"),
      description: t("server.createManualDesc"),
      icon: "lucide:square-pen",
    },
    {
      mode: "toml" as const,
      title: t("server.createToml"),
      description: t("server.createTomlDesc"),
      icon: "lucide:file-code-2",
    },
    {
      mode: "link" as const,
      title: t("server.createLink"),
      description: t("server.createLinkDesc"),
      icon: "lucide:link",
    },
  ];

  // The first screen only asks for the creation method. The form and the
  // import input stay unmounted until a method is chosen.
  if (!mode) {
    return (
      <div className="flex flex-1 min-h-0 flex-col gap-5">
        <PageHeader title={t("server.chooseMethodTitle")} description={t("server.chooseMethodDesc")} />
        <div
          role="group"
          aria-label={t("server.createMethod")}
          className="grid grid-cols-1 gap-4 md:grid-cols-3"
        >
          {methods.map((method) => (
            <button
              key={method.mode}
              type="button"
              onClick={() => navigate(`/servers/new?mode=${method.mode}`)}
              className="group flex flex-col items-start gap-3 rounded-xl border border-[var(--gray-5)] bg-[var(--color-panel-solid)] p-5 text-left transition hover:border-[var(--accent-7)] hover:bg-[var(--accent-2)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent-8)]"
            >
              <span className="flex h-10 w-10 items-center justify-center rounded-lg bg-[var(--accent-3)] text-[var(--accent-11)]">
                <Icon icon={method.icon} width="20" height="20" />
              </span>
              <Text size="4" weight="bold">
                {method.title}
              </Text>
              <Text size="2" color="gray">
                {method.description}
              </Text>
            </button>
          ))}
        </div>
      </div>
    );
  }

  const method = methods.find((item) => item.mode === mode);

  return (
    <div className="flex flex-1 min-h-0 flex-col gap-4">
      <Flex align="center" gap="3" wrap="wrap">
        <Button
          variant="soft"
          color="gray"
          size="2"
          onClick={() => navigate("/servers/new", { replace: true })}
        >
          <Icon icon="lucide:arrow-left" width="15" height="15" />
          {t("server.backToChooseMethod")}
        </Button>
        <Text size="5" weight="bold">
          {method?.title}
        </Text>
      </Flex>

      {/* The flow is keyed by mode, so returning to the picker unmounts it and
          the next method always starts with empty input and preview state. */}
      {mode === "manual" ? (
        <>
          <Box style={{ maxWidth: 560 }}>
            <WizardSteps
              steps={[
                { label: t("server.stepChooseMethod"), icon: "lucide:layout-grid" },
                { label: t("server.stepFillInfo"), icon: "lucide:square-pen" },
              ]}
              current={2}
            />
          </Box>
          <ServerFormPage key={mode} embedded />
        </>
      ) : (
        <ImportPage key={mode} mode={mode} />
      )}
    </div>
  );
}
