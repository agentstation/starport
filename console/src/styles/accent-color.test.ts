import { expect, test } from "vitest";

import tokens from "./tokens.css?raw";

// A checked box or radio is a selected state, so it shows the accent
// (DESIGN.md law 1). The browser default is a blue that reports nothing
// (law 7). The base layer sets accent-color once on html, and the value
// inherits into every native control, so no call site needs a class.
const sources = import.meta.glob(["../**/*.tsx", "!../**/*.test.*"], {
  query: "?raw",
  import: "default",
  eager: true,
}) as Record<string, string>;

function htmlRule(): string {
  const start = tokens.search(/^html \{/m);
  if (start < 0) throw new Error("tokens.css has no html block");
  return tokens.slice(start, tokens.indexOf("\n}", start));
}

test("native checkboxes and radios take the accent from the base layer", () => {
  expect(htmlRule()).toMatch(/accent-color:\s*var\(--accent\);/);
});

test("no call site sets its own accent-color", () => {
  const offenders = Object.entries(sources)
    .filter(([, source]) => /\baccent-(?:\(--accent\)|accent\b|\[)/.test(source))
    .map(([path]) => path);
  expect(offenders).toEqual([]);
  expect(Object.keys(sources).length).toBeGreaterThan(50);
});
