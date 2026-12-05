import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// run-oxlint runs the console's own oxlint binary for the tests of
// lint-plugin.mjs. It is plain JavaScript because the console typechecks
// without Node types; run-oxlint.d.mts gives the tests its signatures.

export const CONSOLE = fileURLToPath(new URL("../..", import.meta.url));
export const PLUGIN = fileURLToPath(new URL("./lint-plugin.mjs", import.meta.url));
const OXLINT = join(CONSOLE, "node_modules", ".bin", "oxlint");

export function runOxlint(args) {
  let output;
  try {
    output = execFileSync(OXLINT, ["--format", "json", ...args], { cwd: CONSOLE, encoding: "utf8" });
  } catch (error) {
    // oxlint exits 1 when an error-level rule reports; the JSON is still on stdout.
    output = String(error?.stdout ?? "");
  }
  return JSON.parse(output).diagnostics;
}

// scratchDir makes a temporary directory outside src, so a fixture never
// reaches a parallel lint of the console.
export function scratchDir() {
  const path = mkdtempSync(join(tmpdir(), "starport-lint-"));
  return {
    path,
    write: (name, text) => {
      const file = join(path, name);
      writeFileSync(file, text);
      return file;
    },
    remove: () => rmSync(path, { recursive: true, force: true }),
  };
}
