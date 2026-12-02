import { expect, test } from "vitest";

// A placeholder is text a reader must read to know what a field takes, so it
// meets AA like every other text. Text 4 is the disabled step only (DESIGN.md
// accessibility) and measures 2.3 to 3.0:1 on the field grounds; Text 3 keeps
// 4.5:1 in both themes.
const sources = import.meta.glob(["../**/*.tsx", "../**/*.ts", "!../**/*.test.*"], {
  query: "?raw",
  import: "default",
  eager: true,
}) as Record<string, string>;

test("no placeholder renders at the disabled text step", () => {
  const offenders = Object.entries(sources)
    .filter(([, source]) => source.includes("placeholder:text-text-4"))
    .map(([path]) => path);
  expect(offenders).toEqual([]);
  expect(Object.keys(sources).length).toBeGreaterThan(50);
});
