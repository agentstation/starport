import { expect, test } from "vitest";

// Every page draws its header through PageHeader (DESIGN.md page header), so
// the title size, the description step, and the place of the primary action
// stay one decision. Chat is the exception: its new-thread view is a centered
// hero over the composer, not a page header.
const routes = import.meta.glob(["../../routes/*.tsx", "!../../routes/*.test.tsx"], {
  query: "?raw",
  import: "default",
  eager: true,
}) as Record<string, string>;

const OWN_HERO = new Set(["../../routes/chat.tsx"]);

test("no route draws its own page title", () => {
  const offenders = Object.entries(routes)
    .filter(([path, source]) => !OWN_HERO.has(path) && source.includes("<h1"))
    .map(([path]) => path);
  expect(offenders).toEqual([]);
  const headed = Object.entries(routes).filter(([, source]) => source.includes("<PageHeader"));
  expect(headed.length).toBeGreaterThanOrEqual(17);
});
