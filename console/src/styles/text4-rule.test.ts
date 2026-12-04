// @vitest-environment node
import { afterAll, describe, expect, it } from "vitest";

import { CONSOLE, PLUGIN, runOxlint, scratchDir } from "./run-oxlint.mjs";

// Text 4 fails AA on every ground, so DESIGN.md keeps it for disabled
// controls alone. The starport/text-4-disabled-only rule in lint-plugin.mjs
// reports a Text 4 class token outside a disabled variant. These tests run
// the real oxlint binary, so they prove the rule loads and reports.

const RULE = "starport(text-4-disabled-only)";

const scratch = scratchDir();
afterAll(() => scratch.remove());

describe("starport/text-4-disabled-only", () => {
  it("reports Text 4 outside a disabled variant in a fixture", () => {
    const config = scratch.write(
      "oxlintrc.json",
      JSON.stringify({ jsPlugins: [PLUGIN], rules: { "starport/text-4-disabled-only": "warn" } }),
    );
    const fixture = scratch.write(
      "Fixture.tsx",
      [
        'export const hint = <p className="text-xs text-text-4">Shown to every reader</p>;',
        'export const faded = <span className="hover:text-text-4/80">Hover</span>;',
        'export const off = <button className="disabled:text-text-4 aria-disabled:text-text-4 data-[disabled]:text-text-4 group-disabled:text-text-4">Off</button>;',
        'export const tone = "text-text-3";',
        "",
      ].join("\n"),
    );

    const found = runOxlint(["-c", config, fixture]).filter((entry) => entry.code === RULE);

    expect(found.map((entry) => entry.message.split('"')[1])).toEqual(["text-text-4", "hover:text-text-4/80"]);
    expect(found.every((entry) => entry.severity === "warning")).toBe(true);
  });

  it("runs at warning level in the console config and finds no Text 4 in the primitives", () => {
    const found = runOxlint(["src/components/ui"]).filter((entry) => entry.code === RULE);
    expect(found).toEqual([]);

    // A call site outside the primitives still trips the rule, as a warning.
    const fixture = scratch.write("CallSite.tsx", 'export const hint = <p className="text-text-4">Readable</p>;\n');
    const reported = runOxlint(["-c", `${CONSOLE}/.oxlintrc.json`, fixture]).filter((entry) => entry.code === RULE);
    expect(reported.map((entry) => entry.severity)).toEqual(["warning"]);
  });
});
