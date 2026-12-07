// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { PANEL_WIDTH } from "@/components/shell/CatalogPanel";
import { PHONE_SCREEN } from "@/lib/useMediaQuery";
import { openConsole, resetGateway, stubGateway } from "@/test/console";

// The catalog indicator belongs to the shell, not to a page. A reader who
// walks from Overview to Models to Chat keeps the same chip in the same
// place, and a small screen keeps it inside the top bar as a 44 px control
// that a thumb reaches.

const SUMMARY = {
  generation_id: "01J9ABCDEFGHJKMNPQRSTVWXYZ",
  generated_at: "2026-09-01T00:00:00Z",
  age_seconds: 7200,
  usable: true,
  freshness: "current",
  providers: 12,
  models: 511,
  next_update_at: "2026-09-02T00:00:00Z",
};

function stubViewport(small: boolean) {
  vi.stubGlobal(
    "matchMedia",
    vi.fn((query: string) => ({
      matches: small && query === PHONE_SCREEN,
      addEventListener: () => {},
      removeEventListener: () => {},
    })),
  );
}

beforeEach(() => {
  stubGateway({
    "/api/v1/catalog": SUMMARY,
    "/api/v1/models": { data: [] },
    "/api/v1/admin/providers": { providers: [] },
    "/api/v1/providers": { providers: [] },
    "/api/v1/presets": { data: [] },
    "/console/identity/providers": { providers: [] },
  });
});
afterEach(resetGateway);

for (const route of ["/", "/models", "/chat"]) {
  test(`the shell renders the catalog chip on ${route}`, async () => {
    stubViewport(false);
    openConsole(route);

    const chip = await screen.findByTestId("catalog-chip");
    expect(chip.tagName).toBe("BUTTON");
    expect(screen.getByTestId("catalog-slot")).toBeTruthy();
  });
}

// The chip clearance pads the first row of a page (DESIGN.md page header),
// not the full page. When the full page took it, a table below the header
// lost the chip's width and scrolled inside a narrow column at 768 px. The
// selectors come from the shell's own class list, so the test reads the rule
// that the browser applies.
test("the chip clearance pads the first row of the page and not the page", async () => {
  stubViewport(false);
  openConsole("/models");

  await screen.findByTestId("catalog-chip");
  const gate = document.querySelector<HTMLElement>("#main [data-access-gate]");
  expect(gate).not.toBeNull();
  await waitFor(() => expect(gate?.hidden).toBe(false));
  const page = gate?.firstElementChild;
  const firstRow = page?.firstElementChild;
  expect(firstRow?.querySelector("h1")?.textContent).toBe("Models");

  const padded = document.querySelector<HTMLElement>('#main [class*="pr-(--catalog-clearance)"]');
  const suffix = "]:pr-(--catalog-clearance)";
  const selectors = (padded?.className ?? "")
    .split(" ")
    .filter((name) => name.startsWith("[&") && name.endsWith(suffix))
    .map((name) => name.slice(1, -suffix.length).replaceAll("&", ":scope"));
  expect(selectors.length).toBeGreaterThan(0);
  const matched = new Set(selectors.flatMap((selector) => [...padded!.querySelectorAll(selector)]));

  expect([...matched]).toEqual([firstRow]);
});

test("a small screen drops the header slot and puts a 44 px control in the top bar", async () => {
  stubViewport(true);
  // The top bar is a lazy chunk; load it so the first query finds it.
  await import("@/components/shell/SmallScreenNav");
  openConsole("/models");

  const chip = await screen.findByTestId("catalog-chip");
  expect(chip.getAttribute("class")).toContain("size-11");
  expect(screen.getByTestId("top-bar-status").contains(chip)).toBe(true);
  expect(screen.queryByTestId("catalog-slot")).toBeNull();
  // The icon-only control carries the verdict and the age in its name.
  const named = await screen.findByLabelText(/Catalog 2h old, fresh\./);
  expect(named).toBe(chip);
});

test("the panel the chip opens is bounded to the viewport", async () => {
  stubViewport(false);
  openConsole("/");

  const chip = await screen.findByTestId("catalog-chip");
  fireEvent.click(chip);

  const panel = await screen.findByTestId("catalog-panel");
  expect(panel.getAttribute("class")).toContain(PANEL_WIDTH);
  expect(chip.getAttribute("aria-expanded")).toBe("true");
});
