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

/** Settings written by a successful setup describe the persisted profile. */
export function isKnownInitialized(
  settings: Pick<SetupSystemSettings, "initialized"> | null | undefined,
): boolean {
  return settings?.initialized === true;
}

export interface SetupGuardState {
  /** True only when setup finished in this tab/session. */
  sessionInitialized: boolean;
  /**
   * Persisted from an earlier session. Deliberately ignored: localStorage
   * survives a server-side reset, so it must never skip the server check.
   */
  persistedInitialized: boolean;
}

/**
 * Decides whether the route guard still has to ask the server.
 * Only an initialization completed in this session may skip the round trip;
 * a persisted `initialized` flag cannot, because the server database may have
 * been reset since it was written.
 */
export function requiresInitializationCheck(state: SetupGuardState): boolean {
  return state.sessionInitialized !== true;
}

/**
 * Records the completed initialization in the shared store, then navigates in
 * the same tick so no extra initialized round trip can race the success. The
 * session marker is separate from the persisted settings, so a later reload
 * still verifies against the server.
 */
export function applySetupSuccess(options: {
  language: Language;
  setSettings: (settings: SetupSystemSettings) => void;
  markSessionInitialized: () => void;
  navigate: (path: string, options: { replace: boolean }) => void;
}): void {
  options.setSettings({ initialized: true, defaultLanguage: options.language });
  options.markSessionInitialized();
  options.navigate("/login", { replace: true });
}
