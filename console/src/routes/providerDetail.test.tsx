// @vitest-environment jsdom
import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const CATALOG = { providers: [{ id: "acme", name: "Acme" }] };
const INCIDENTS = {
  "/api/v1/admin/providers/acme/incidents": {
    provider_id: "acme",
    log: { availability: "unpublished" },
  },
};

function status(credential: { state: string; usable?: boolean }) {
  return {
    providers: [
      {
        provider_id: "acme",
        adapter: { state: "ready" },
        operator_credential: credential,
        offerings: [
          { provider_model_id: "model-one", state: "healthy", routing: { state: "routable" } },
          { provider_model_id: "model-two", state: "healthy", routing: { state: "routable" } },
        ],
      },
    ],
  };
}

// With no environment credential and an empty shared plane, no request has
// tested a circuit: the header, the health panel, and the table all say so.
test("a provider with no credential reads Not checked, not healthy", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": CATALOG,
    "/api/v1/admin/providers": status({ state: "not_configured", usable: false }),
    "/api/v1/providers/acme/credentials": { credentials: [] },
  });
  openConsole("/providers/acme");

  const panel = await screen.findByTestId("health-panel", {}, { timeout: 5000 });
  await waitFor(() =>
    expect(within(panel).getByTestId("circuit-breakdown").textContent).toContain("Not checked"),
  );
  expect(within(panel).getByTestId("circuit-breakdown").textContent).not.toContain("Healthy");
  for (const badge of screen.getAllByTestId("health-badge")) {
    expect(badge.textContent).toBe("not checked");
  }
  const table = screen.getByRole("table", { name: "Served models" });
  expect(within(table).getAllByText("Not checked")).toHaveLength(2);
  expect(table.textContent).not.toMatch(/_/);
});

// A stored shared credential pays for requests, so the circuits record real
// checks even though the environment holds no key.
test("a provider with a shared credential shows its circuits", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": CATALOG,
    "/api/v1/admin/providers": status({ state: "not_configured", usable: false }),
    "/api/v1/providers/acme/credentials": {
      credentials: [{ id: "cred-1", provider: "acme", label: "Team key" }],
    },
  });
  openConsole("/providers/acme");

  const panel = await screen.findByTestId("health-panel", {}, { timeout: 5000 });
  await waitFor(() =>
    expect(within(panel).getByTestId("circuit-breakdown").textContent).toContain("Healthy"),
  );
  expect(within(panel).getByTestId("health-badge").textContent).toBe("healthy");
});

// A failed catalog read is a failure with a retry, never "not in the catalog".
test("a provider detail whose catalog read fails shows the failure", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": () => json({ error: { message: "catalog unavailable" } }, 500),
    "/api/v1/admin/providers": status({ state: "ready", usable: true }),
  });
  openConsole("/providers/acme");

  expect(
    await screen.findByText(/Could not load the provider catalog/, {}, { timeout: 5000 }),
  ).toBeTruthy();
  expect(screen.queryByText(/not in the current catalog snapshot/)).toBeNull();
  const back = document.querySelector('[data-slot="back-link"]');
  expect(back?.getAttribute("href")).toBe("/providers");
});
