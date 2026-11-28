/**
 * Single source of truth for the application language.
 *
 * `user-language` stores an explicit choice made by the user. The legacy
 * `language` key was written by the setup page before the shared resolver
 * existed and is migrated once, then removed.
 */
export type Language = "en" | "zh";

export const USER_LANGUAGE_KEY = "user-language";
export const LEGACY_LANGUAGE_KEY = "language";

export interface LanguageStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

function isLanguage(value: unknown): value is Language {
  return value === "en" || value === "zh";
}

/** Maps a BCP 47-ish tag (zh-CN, zh_Hant, en-US) to a supported language. */
export function normalizeLanguageTag(tag: string): Language | null {
  const base = tag.trim().toLowerCase().replace(/_/g, "-").split("-")[0];
  return isLanguage(base) ? base : null;
}

function readItem(storage: LanguageStorage, key: string): string | null {
  try {
    return storage.getItem(key);
  } catch {
    return null;
  }
}

function writeItem(storage: LanguageStorage, key: string, value: string): void {
  try {
    storage.setItem(key, value);
  } catch {
    // Blocked or full storage must never break startup.
  }
}

function removeItem(storage: LanguageStorage, key: string): void {
  try {
    storage.removeItem(key);
  } catch {
    // Blocked storage must never break startup.
  }
}

/** Returns the browser's own storage, or null when access is blocked. */
export function defaultLanguageStorage(): LanguageStorage | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

/** Picks the first supported entry from ordered preferences, then the primary tag. */
export function resolveBrowserLanguage(
  languages: readonly string[] | null | undefined,
  primaryLanguage?: string | null,
): Language {
  for (const tag of languages ?? []) {
    const language = normalizeLanguageTag(tag);
    if (language) return language;
  }
  return normalizeLanguageTag(primaryLanguage ?? "") ?? "en";
}

function readBrowserPreferences(): { languages: readonly string[]; primary: string | null } {
  if (typeof navigator === "undefined") {
    return { languages: [], primary: null };
  }
  return {
    languages: Array.isArray(navigator.languages) ? navigator.languages : [],
    primary: navigator.language || null,
  };
}

/**
 * Reads an explicitly stored language, migrating a valid legacy value once.
 * Invalid values are removed; storage failures are treated as "no preference".
 */
export function readStoredLanguage(
  storage: LanguageStorage | null = defaultLanguageStorage(),
): Language | null {
  if (!storage) return null;

  const stored = readItem(storage, USER_LANGUAGE_KEY);
  if (stored !== null) {
    if (isLanguage(stored)) {
      removeItem(storage, LEGACY_LANGUAGE_KEY);
      return stored;
    }
    removeItem(storage, USER_LANGUAGE_KEY);
  }

  const legacy = readItem(storage, LEGACY_LANGUAGE_KEY);
  if (legacy !== null) {
    if (isLanguage(legacy)) {
      // Keep the legacy value when the write fails so a later load can retry.
      writeItem(storage, USER_LANGUAGE_KEY, legacy);
      if (readItem(storage, USER_LANGUAGE_KEY) === legacy) {
        removeItem(storage, LEGACY_LANGUAGE_KEY);
      }
      return legacy;
    }
    removeItem(storage, LEGACY_LANGUAGE_KEY);
  }

  return null;
}

/** Initial language for i18next and the language provider. */
export function resolveInitialLanguage(
  storage: LanguageStorage | null = defaultLanguageStorage(),
  languages?: readonly string[] | null,
  primaryLanguage?: string | null,
): Language {
  const stored = readStoredLanguage(storage);
  if (stored) return stored;

  const preferences = languages === undefined ? readBrowserPreferences() : null;
  return resolveBrowserLanguage(
    preferences ? preferences.languages : languages,
    primaryLanguage ?? preferences?.primary,
  );
}

/** Persists an explicit user choice. Returns false when storage is blocked. */
export function persistLanguage(
  language: Language,
  storage: LanguageStorage | null = defaultLanguageStorage(),
): boolean {
  if (!storage) return false;
  try {
    storage.setItem(USER_LANGUAGE_KEY, language);
    return true;
  } catch {
    return false;
  }
}

/** Removes the explicit choice so browser detection takes over again. */
export function clearStoredLanguage(
  storage: LanguageStorage | null = defaultLanguageStorage(),
): void {
  if (!storage) return;
  removeItem(storage, USER_LANGUAGE_KEY);
  removeItem(storage, LEGACY_LANGUAGE_KEY);
}
