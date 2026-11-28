import { Box, Flex, Text } from "@radix-ui/themes";
import { Icon } from "@iconify/react";

export interface WizardStep {
  label: string;
  icon: string;
}

interface WizardStepsProps {
  steps: WizardStep[];
  /** 1-based index of the active step. Earlier steps are shown as completed. */
  current: number;
}

export function WizardSteps({ steps, current }: WizardStepsProps) {
  return (
    <Flex align="center" gap="0">
      {steps.map((step, i) => {
        const idx = i + 1;
        const done = current > idx;
        const active = current === idx;
        return (
          <Flex key={step.label} align="center" style={{ flex: 1 }}>
            <Flex direction="column" align="center" gap="1" style={{ flex: 1 }}>
              <Box
                style={{
                  width: 36,
                  height: 36,
                  borderRadius: "50%",
                  display: "flex",
                  alignItems: "center",
                  justifyContent: "center",
                  background: done
                    ? "var(--green-9)"
                    : active
                      ? "var(--accent-9)"
                      : "var(--gray-4)",
                  color: done || active ? "white" : "var(--gray-9)",
                  transition: "background 0.3s",
                }}
              >
                {done ? (
                  <Icon icon="lucide:check" width="16" height="16" />
                ) : (
                  <Icon icon={step.icon} width="16" height="16" />
                )}
              </Box>
              <Text size="1" color={active ? "blue" : "gray"} weight={active ? "bold" : "regular"}>
                {step.label}
              </Text>
            </Flex>
            {i < steps.length - 1 && (
              <Box
                style={{
                  height: 2,
                  flex: 1,
                  background: done ? "var(--green-9)" : "var(--gray-4)",
                  marginBottom: 20,
                  transition: "background 0.3s",
                }}
              />
            )}
          </Flex>
        );
      })}
    </Flex>
  );
}
