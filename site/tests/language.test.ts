import { test } from "node:test";
import assert from "node:assert/strict";
import {
  LEGACY_LANGUAGE_KEY,
  USER_LANGUAGE_KEY,
  clearStoredLanguage,
  normalizeLanguageTag,
  persistLanguage,
  readStoredLanguage,
  resolveBrowserLanguage,
  resolveInitialLanguage,
} from "../src/lib/language";

class MemoryStorage {
  values: Map<string, string>;
  failGet = false;
  failSet = false;
  failRemove = false;

  constructor(initial: Record<string, string> = {}) {
    this.values = new Map(Object.entries(initial));
  }

  getItem(key: string): string | null {
    if (this.failGet) throw new Error("storage blocked");
    return this.values.get(key) ?? null;
  }

  setItem(key: string, value: string): void {
    if (this.failSet) throw new Error("storage full");
    this.values.set(key, value);
  }

  removeItem(key: string): void {
    if (this.failRemove) throw new Error("storage blocked");
    this.values.delete(key);
  }

  has(key: string): boolean {
    return this.values.has(key);
  }
}

test("normalizes Chinese regional and script tags to zh", () => {
  for (const tag of ["zh-CN", "zh-TW", "zh-HK", "zh-Hans", "zh-Hant", "zh_hans_cn"]) {
    assert.equal(normalizeLanguageTag(tag), "zh", tag);
  }
});

test("normalizes English tags and rejects unsupported languages", () => {
  assert.equal(normalizeLanguageTag("en-US"), "en");
  assert.equal(normalizeLanguageTag("EN-gb"), "en");
  assert.equal(normalizeLanguageTag("ja-JP"), null);
  assert.equal(normalizeLanguageTag("de-DE"), null);
  assert.equal(normalizeLanguageTag(""), null);
});

test("uses the first supported language in ordered preferences", () => {
  assert.equal(resolveBrowserLanguage(["ja-JP", "zh-CN", "en-US"]), "zh");
  assert.equal(resolveBrowserLanguage(["de-DE", "zh-HK"]), "zh");
  assert.equal(resolveBrowserLanguage(["ja-JP", "de-DE"], "zh-TW"), "zh");
  assert.equal(resolveBrowserLanguage([], "en-US"), "en");
});

test("falls back to English when no browser preference is supported", () => {
  assert.equal(resolveBrowserLanguage(["ja-JP", "de-DE"], "ja-JP"), "en");
  assert.equal(resolveBrowserLanguage([], null), "en");
});

test("a valid user-language wins over browser preferences", () => {
  const storage = new MemoryStorage({ [USER_LANGUAGE_KEY]: "zh" });
  assert.equal(readStoredLanguage(storage), "zh");
  assert.equal(resolveInitialLanguage(storage, ["en-US"]), "zh");
});

test("migrates a valid legacy language key once and removes it", () => {
  const storage = new MemoryStorage({ [LEGACY_LANGUAGE_KEY]: "zh" });

  assert.equal(readStoredLanguage(storage), "zh");
  assert.equal(storage.getItem(USER_LANGUAGE_KEY), "zh");
  assert.equal(storage.has(LEGACY_LANGUAGE_KEY), false);
});

test("ignores and clears invalid stored values", () => {
  const storage = new MemoryStorage({
    [USER_LANGUAGE_KEY]: "fr",
    [LEGACY_LANGUAGE_KEY]: "ja-JP",
  });

  assert.equal(readStoredLanguage(storage), null);
  assert.equal(storage.has(USER_LANGUAGE_KEY), false);
  assert.equal(storage.has(LEGACY_LANGUAGE_KEY), false);
  assert.equal(resolveInitialLanguage(storage, ["zh-CN"]), "zh");
});

test("blocked storage does not throw and falls back to browser language", () => {
  const storage = new MemoryStorage({ [USER_LANGUAGE_KEY]: "zh" });
  storage.failGet = true;

  assert.doesNotThrow(() => readStoredLanguage(storage));
  assert.equal(readStoredLanguage(storage), null);
  assert.equal(resolveInitialLanguage(storage, ["zh-TW"]), "zh");

  const nullStorage = null;
  assert.equal(resolveInitialLanguage(nullStorage, ["en-US"]), "en");
});

test("a failed write during migration still returns the legacy language", () => {
  const storage = new MemoryStorage({ [LEGACY_LANGUAGE_KEY]: "zh" });
  storage.failSet = true;

  assert.equal(readStoredLanguage(storage), "zh");
  assert.equal(storage.has(LEGACY_LANGUAGE_KEY), true);
});

test("manual choice persists and survives a refresh", () => {
  const storage = new MemoryStorage();

  assert.equal(persistLanguage("zh", storage), true);
  assert.equal(storage.getItem(USER_LANGUAGE_KEY), "zh");
  assert.equal(resolveInitialLanguage(storage, ["en-US"]), "zh");
});

test("clearing the manual choice returns to browser detection", () => {
  const storage = new MemoryStorage({
    [USER_LANGUAGE_KEY]: "zh",
    [LEGACY_LANGUAGE_KEY]: "zh",
  });

  clearStoredLanguage(storage);
  assert.equal(storage.has(USER_LANGUAGE_KEY), false);
  assert.equal(storage.has(LEGACY_LANGUAGE_KEY), false);
  assert.equal(resolveInitialLanguage(storage, ["en-US"]), "en");
});
