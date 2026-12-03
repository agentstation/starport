// @vitest-environment node
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, describe, expect, it } from "vitest";

// Text 4 fails AA on every ground, so DESIGN.md keeps it for disabled
// controls alone. The starport/text-4-disabled-only rule in lint-plugin.mjs
// reports a Text 4 class token outside a disabled variant. These tests run
// the real oxlint binary, so they prove the rule loads and reports.

const CONSOLE = fileURLToPath(new URL("../..", import.meta.url));
const OXLINT = join(CONSOLE, "node_modules", ".bin", "oxlint");
const PLUGIN = fileURLToPath(new URL("./lint-plugin.mjs", import.meta.url));
const RULE = "starport(text-4-disabled-only)";

type Diagnostic = { code: string; severity: string; filename: string; message: string };

function lint(args: string[]): Diagnostic[] {
  let output: string;
  try {
    output = execFileSync(OXLINT, ["--format", "json", ...args], { cwd: CONSOLE, encoding: "utf8" });
  } catch (error) {
    // oxlint exits 1 when an error-level rule reports; the JSON is still on stdout.
    output = String((error as { stdout?: string }).stdout ?? "");
  }
  return (JSON.parse(output) as { diagnostics: Diagnostic[] }).diagnostics;
}

const scratch = mkdtempSync(join(tmpdir(), "starport-text4-"));
afterAll(() => rmSync(scratch, { recursive: true, force: true }));

describe("starport/text-4-disabled-only", () => {
  it("reports Text 4 outside a disabled variant in a fixture", () => {
    const config = join(scratch, "oxlintrc.json");
    writeFileSync(
      config,
      JSON.stringify({ jsPlugins: [PLUGIN], rules: { "starport/text-4-disabled-only": "warn" } }),
    );
    const fixture = join(scratch, "Fixture.tsx");
    writeFileSync(
      fixture,
      [
        'export const hint = <p className="text-xs text-text-4">Shown to every reader</p>;',
        'export const faded = <span className="hover:text-text-4/80">Hover</span>;',
        'export const off = <button className="disabled:text-text-4 aria-disabled:text-text-4 data-[disabled]:text-text-4 group-disabled:text-text-4">Off</button>;',
        'export const tone = "text-text-3";',
        "",
      ].join("\n"),
    );

    const found = lint(["-c", config, fixture]).filter((entry) => entry.code === RULE);

    expect(found.map((entry) => entry.message.split('"')[1])).toEqual(["text-text-4", "hover:text-text-4/80"]);
    expect(found.every((entry) => entry.severity === "warning")).toBe(true);
  });

  it("runs at warning level in the console config and finds no Text 4 in the primitives", () => {
    const found = lint(["src/components/ui"]).filter((entry) => entry.code === RULE);
    expect(found).toEqual([]);

    // A call site outside the primitives still trips the rule, as a warning.
    const fixture = join(scratch, "CallSite.tsx");
    writeFileSync(fixture, 'export const hint = <p className="text-text-4">Readable</p>;\n');
    const reported = lint(["-c", join(CONSOLE, ".oxlintrc.json"), fixture]).filter((entry) => entry.code === RULE);
    expect(reported.map((entry) => entry.severity)).toEqual(["warning"]);
  });
});
