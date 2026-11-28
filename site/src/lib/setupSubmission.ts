import type { Language } from "./language";

export interface SetupInitializeInput {
  email: string;
  password: string;
  language: Language;
}

export type SetupSubmissionOutcome =
  | { status: "success" }
  | { status: "error"; error: unknown }
  | { status: "ignored" };

export interface SetupSubmitter {
  submit(input: SetupInitializeInput): Promise<SetupSubmissionOutcome>;
  isLocked(): boolean;
}

/**
 * Synchronously locks the first submission and only unlocks on failure.
 * A successful setup stays locked until the hook is unmounted.
 */
export function createSetupSubmitter(
  request: (input: SetupInitializeInput) => Promise<unknown>,
): SetupSubmitter {
  let locked = false;

  return {
    async submit(input) {
      if (locked) return { status: "ignored" };
      locked = true;

      try {
        await request(input);
        return { status: "success" };
      } catch (error) {
        locked = false;
        return { status: "error", error };
      }
    },
    isLocked() {
      return locked;
    },
  };
}

export interface SetupSystemSettings {
  initialized: boolean;
  defaultLanguage: Language;
}

/** Settings written by a successful setup are authoritative for route guards. */
export function isKnownInitialized(
  settings: Pick<SetupSystemSettings, "initialized"> | null | undefined,
): boolean {
  return settings?.initialized === true;
}

/**
 * Records the completed initialization in the shared store, then navigates in
 * the same tick so no extra initialized round trip can race the success.
 */
export function applySetupSuccess(options: {
  language: Language;
  setSettings: (settings: SetupSystemSettings) => void;
  navigate: (path: string, options: { replace: boolean }) => void;
}): void {
  options.setSettings({ initialized: true, defaultLanguage: options.language });
  options.navigate("/login", { replace: true });
}
