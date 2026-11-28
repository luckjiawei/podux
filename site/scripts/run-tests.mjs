import { execFileSync } from "node:child_process";
import { mkdirSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const siteDir = dirname(dirname(fileURLToPath(import.meta.url)));
// Node's test runner ignores paths inside node_modules, so the compiled tests
// live in <site>/.tmp/tests (git-ignored) instead.
const outDir = join(siteDir, ".tmp", "tests");

rmSync(outDir, { recursive: true, force: true });
execFileSync(join(siteDir, "node_modules", ".bin", "tsc"), ["-p", "tsconfig.tests.json"], {
  cwd: siteDir,
  stdio: "inherit",
});

// The application package is ESM; the compiled CommonJS tests need their own
// scope marker so Node loads them as CommonJS.
mkdirSync(outDir, { recursive: true });
writeFileSync(join(outDir, "package.json"), '{"type":"commonjs"}\n');

// Directory arguments are not expanded by every Node version, so list the
// compiled test files explicitly.
const testDir = join(outDir, "tests");
const testFiles = readdirSync(testDir)
  .filter((name) => name.endsWith(".test.js"))
  .map((name) => join(testDir, name));

if (testFiles.length === 0) {
  throw new Error(`no compiled tests found in ${testDir}`);
}

execFileSync(process.execPath, ["--test", ...testFiles], {
  cwd: siteDir,
  stdio: "inherit",
});
