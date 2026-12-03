// @vitest-environment jsdom
import { fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { PHONE_SCREEN } from "@/lib/useMediaQuery";
import { openConsole, resetGateway, stubGateway } from "@/test/console";

// CPL-G1. Below 768 px the sidebar is a sheet behind a top-bar trigger and
// the model picker is a bottom sheet. The viewport is a matchMedia answer,
// so the same tree renders both layouts here.
const MODELS = {
  data: [
    {
      id: "openai/gpt-x",
      name: "GPT X",
      offerings: [
        { provider: "openai", provider_model_id: "gpt-x", operations: ["chat-completions"] },
      ],
    },
  ],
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
    "/api/v1/models": MODELS,
    // OpenAI holds a usable credential, so chat opens on its composer
    // rather than on the empty state that leads to Providers.
    "/api/v1/admin/providers": {
      providers: [{ provider_id: "openai", operator_credential: { usable: true } }],
    },
    "/api/v1/providers": { providers: [] },
    "/api/v1/presets": { data: [] },
    "/console/identity/providers": { providers: [] },
  });
});
afterEach(resetGateway);

test("a 375 px screen gets a top bar whose trigger opens the navigation sheet", async () => {
  stubViewport(true);
  // The top bar is a lazy chunk; load it so the first query finds it.
  await import("@/components/shell/SmallScreenNav");
  openConsole("/models");
  // The first render of the file loads the shell; a loaded runner needs
  // more than the one-second default.
  const trigger = await screen.findByRole("button", { name: "Open navigation" }, { timeout: 5000 });
  expect(screen.queryByRole("navigation", { name: "Console" })).toBeNull();
  fireEvent.click(trigger);
  const sheet = await screen.findByRole("dialog", { name: "Navigation" });
  expect(within(sheet).getByRole("link", { name: "Models" })).toBeTruthy();
  // The sheet scrolls as one column. A nav that scrolled on its own would
  // hide its last group behind the footer, out of reach of the sheet scroll.
  const nav = within(sheet).getByRole("navigation", { name: "Console" });
  expect(nav.className).not.toContain("overflow-y-auto");
  expect(sheet.className).toContain("overflow-y-auto");
  expect(within(nav).getByRole("link", { name: "Settings" })).toBeTruthy();
  // Every row in the sheet is a 44 px touch target, the footer rows too.
  const rows = [
    within(nav).getByRole("link", { name: "Settings" }),
    within(sheet).getByRole("button", { name: /theme — switch to/ }),
    within(sheet).getByRole("link", { name: "GitHub" }),
  ];
  for (const row of rows) expect(row.className.split(/\s+/)).toContain("h-11");
});

test("a desktop screen keeps the sidebar and has no sheet trigger", async () => {
  stubViewport(false);
  openConsole("/models");
  await screen.findByRole("navigation", { name: "Console" });
  expect(screen.queryByRole("button", { name: "Open navigation" })).toBeNull();
});

test("the model picker opens as a bottom sheet on a small screen", async () => {
  stubViewport(true);
  openConsole("/chat");
  fireEvent.click(await screen.findByRole("button", { name: "Choose model" }));
  const sheet = await screen.findByRole("dialog", { name: "Choose model" });
  // The desktop popover is a dialog too; the slot tells the two apart.
  expect(sheet.getAttribute("data-slot")).toBe("sheet-content");
  expect(within(sheet).getByRole("option", { name: /gpt-x/i })).toBeTruthy();
});
