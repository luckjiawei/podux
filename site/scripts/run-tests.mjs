import { execFileSync } from "node:child_process";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const siteDir = dirname(dirname(fileURLToPath(import.meta.url)));
const outDir = join(siteDir, "node_modules", ".tmp", "tests");

rmSync(outDir, { recursive: true, force: true });
execFileSync(join(siteDir, "node_modules", ".bin", "tsc"), ["-p", "tsconfig.tests.json"], {
  cwd: siteDir,
  stdio: "inherit",
});

// The application package is ESM; the compiled CommonJS tests need their own
// scope marker so Node loads them as CommonJS.
mkdirSync(outDir, { recursive: true });
writeFileSync(join(outDir, "package.json"), '{"type":"commonjs"}\n');

execFileSync(process.execPath, ["--test", join(outDir, "tests")], {
  cwd: siteDir,
  stdio: "inherit",
});
