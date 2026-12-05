// @vitest-environment node
import { afterAll, describe, expect, it } from "vitest";

import { CONSOLE, PLUGIN, runOxlint, scratchDir } from "./run-oxlint.mjs";

// A plain table composes the Table parts in components/ui/table.tsx, which
// own its styling and its column scopes. The starport/table-primitive rule
// in lint-plugin.mjs reports a raw table element. These tests run the real
// oxlint binary, so they prove the rule loads and reports.

const RULE = "starport(table-primitive)";

const scratch = scratchDir();
afterAll(() => scratch.remove());

describe("starport/table-primitive", () => {
  it("reports every raw table element and leaves the Table parts alone", () => {
    const config = scratch.write(
      "oxlintrc.json",
      JSON.stringify({ jsPlugins: [PLUGIN], rules: { "starport/table-primitive": "warn" } }),
    );
    const fixture = scratch.write(
      "Fixture.tsx",
      [
        "export const raw = (",
        "  <table>",
        "    <caption>Files</caption>",
        "    <thead><tr><th>Name</th></tr></thead>",
        "    <tbody><tr><td>a.txt</td></tr></tbody>",
        "    <tfoot><tr><td>1 file</td></tr></tfoot>",
        "  </table>",
        ");",
        "export const parts = <Table><TableBody><TableRow><TableCell>a.txt</TableCell></TableRow></TableBody></Table>;",
        "",
      ].join("\n"),
    );

    const found = runOxlint(["-c", config, fixture]).filter((entry) => entry.code === RULE);

    expect(found.map((entry) => entry.message.match(/<(\w+)>/)?.[1])).toEqual([
      "table",
      "caption",
      "thead",
      "tr",
      "th",
      "tbody",
      "tr",
      "td",
      "tfoot",
      "tr",
      "td",
    ]);
    expect(found.every((entry) => entry.severity === "warning")).toBe(true);
  });

  it("runs at error level in the console config, outside src/components/ui only", () => {
    // table.tsx renders the raw elements; the rest of the console composes it.
    const found = runOxlint(["src"]).filter((entry) => entry.code === RULE);
    expect(found).toEqual([]);

    const fixture = scratch.write("CallSite.tsx", "export const cell = <td>raw</td>;\n");
    const reported = runOxlint(["-c", `${CONSOLE}/.oxlintrc.json`, fixture]).filter((entry) => entry.code === RULE);
    expect(reported.map((entry) => entry.severity)).toEqual(["error"]);
  });
});
