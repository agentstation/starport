// @vitest-environment jsdom
import { screen, within } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const AUTHOR = {
  id: "acme",
  name: "Acme Labs",
  models: ["acme/test-model-one", "acme/retired-model"],
};

const MODEL = {
  id: "acme/test-model-one",
  name: "Test Model One",
  context_length: 128000,
  offerings: [
    {
      provider: "acme",
      provider_model_id: "test-model-one",
      pricing: { prompt: "0.000001", completion: "0.000002" },
    },
  ],
};

// A failed author read is a failure with a retry, not a missing author.
test("an author detail whose read fails shows the failure and a retry", async () => {
  stubGateway({
    "/api/v1/authors/acme": () => json({ error: { message: "catalog unavailable" } }, 500),
    "/api/v1/models": { data: [MODEL] },
  });
  openConsole("/authors/acme");

  const alert = await screen.findByRole("alert", {}, { timeout: 5000 });
  expect(alert.textContent).toContain("Could not load this author");
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(screen.queryByText(/not in the current catalog snapshot/)).toBeNull();
  expect(screen.queryByText(/Failed to load/)).toBeNull();
});

// The author's models are one table: a model the snapshot holds links to
// its detail, and one it does not hold keeps its row without a link.
test("an author detail lists its models in one table", async () => {
  stubGateway({
    "/api/v1/authors/acme": AUTHOR,
    "/api/v1/models": { data: [MODEL] },
  });
  openConsole("/authors/acme");

  const table = await screen.findByRole("table", { name: "Models by Acme Labs" }, { timeout: 5000 });
  const rows = within(table).getAllByTestId("author-model-row");
  expect(rows).toHaveLength(2);

  const held = rows.find((row) => row.textContent?.includes("Test Model One"));
  expect(held?.querySelector('a[href="/models/acme%2Ftest-model-one"]')).toBeTruthy();

  const missing = rows.find((row) => row.textContent?.includes("Not in this snapshot"));
  expect(missing).toBeTruthy();
  expect(missing?.querySelector("a")).toBeNull();

  const back = document.querySelector('[data-slot="back-link"]');
  expect(back?.getAttribute("href")).toBe("/authors");
});
