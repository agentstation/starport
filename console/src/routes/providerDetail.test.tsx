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

// status answers the runtime status for acme. sharedCredentials is the
// gateway's count of stored shared credentials; null leaves the field out,
// which is what the gateway sends when it cannot read the shared plane.
function status(credential: { state: string; usable?: boolean }, sharedCredentials: number | null) {
  return {
    providers: [
      {
        provider_id: "acme",
        adapter: { state: "ready" },
        operator_credential: credential,
        ...(sharedCredentials === null ? {} : { shared_credentials: sharedCredentials }),
        offerings: [
          { provider_model_id: "model-one", state: "healthy", routing: { state: "routable" } },
          { provider_model_id: "model-two", state: "healthy", routing: { state: "routable" } },
        ],
      },
    ],
  };
}

const NO_ENV = { state: "not_configured", usable: false };
const STORED = { credentials: [{ id: "cred-1", provider: "acme", label: "Team key" }] };
const LIST_FAILS = () => json({ error: { message: "shared store unavailable" } }, 500);

// expectCircuits waits for the health panel and checks that the header, the
// panel, the count line, and the table agree: circuits checked, or not.
async function expectCircuits(checked: boolean) {
  const panel = await screen.findByTestId("health-panel", {}, { timeout: 5000 });
  const want = checked ? "Healthy" : "Not checked";
  await waitFor(() =>
    expect(within(panel).getByTestId("circuit-breakdown").textContent).toContain(want),
  );
  expect(within(panel).getByTestId("circuit-breakdown").textContent).not.toContain(
    checked ? "Not checked" : "Healthy",
  );
  for (const badge of screen.getAllByTestId("health-badge")) {
    expect(badge.textContent).toBe(checked ? "healthy" : "not checked");
  }
  expect(
    screen.getByText(checked ? "2 of 2 models available" : "2 models, not checked"),
  ).toBeTruthy();
  const table = screen.getByRole("table", { name: "Served models" });
  expect(within(table).queryAllByText("Not checked")).toHaveLength(checked ? 0 : 2);
  expect(table.textContent).not.toMatch(/_/);
}

// The page takes its credential answer from the console's one rule
// (lib/providerCredential.ts): the environment credential, then the shared
// count in the runtime status. The stored-credential list is the credential
// card's display; it does not decide whether a circuit was checked.

test("operator: a usable environment credential shows the circuits", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": CATALOG,
    "/api/v1/admin/providers": status({ state: "ready", usable: true }, 0),
    "/api/v1/providers/acme/credentials": { credentials: [] },
  });
  openConsole("/providers/acme");

  await expectCircuits(true);
});

// A stored shared credential pays for requests, so the circuits record real
// checks even though the environment holds no key.
test("shared: a stored shared credential shows the circuits", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": CATALOG,
    "/api/v1/admin/providers": status(NO_ENV, 1),
    "/api/v1/providers/acme/credentials": STORED,
  });
  openConsole("/providers/acme");

  await expectCircuits(true);
});

// The runtime status says no shared credential is stored, so no request
// tested a circuit. A failed read of the credential list does not change
// that answer.
test("none: no credential reads Not checked, even when the credential list fails", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": CATALOG,
    "/api/v1/admin/providers": status(NO_ENV, 0),
    "/api/v1/providers/acme/credentials": LIST_FAILS,
  });
  openConsole("/providers/acme");

  await expectCircuits(false);
});

// The runtime status could not read the shared plane, so the console cannot
// tell whether a credential pays; it claims nothing and shows the circuits.
// An empty credential list does not turn that into "no credential", and the
// credential card says Unknown, not "Nothing pays".
test("unknown: an unread shared plane claims nothing and shows the circuits", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": CATALOG,
    "/api/v1/admin/providers": status(NO_ENV, null),
    "/api/v1/providers/acme/credentials": { credentials: [] },
  });
  openConsole("/providers/acme");

  await expectCircuits(true);
  const card = screen.getByTestId("provider-credential-card");
  await waitFor(() => expect(within(card).getByText("Unknown")).toBeTruthy());
  expect(card.textContent).not.toContain("Nothing pays");
});

// A failed catalog read is a failure with a retry, never "not in the catalog".
test("a provider detail whose catalog read fails shows the failure", async () => {
  stubGateway({
    ...INCIDENTS,
    "/api/v1/providers": () => json({ error: { message: "catalog unavailable" } }, 500),
    "/api/v1/admin/providers": status({ state: "ready", usable: true }, 0),
  });
  openConsole("/providers/acme");

  expect(
    await screen.findByText(/Could not load the provider catalog/, {}, { timeout: 5000 }),
  ).toBeTruthy();
  expect(screen.queryByText(/not in the current catalog snapshot/)).toBeNull();
  const back = document.querySelector('[data-slot="back-link"]');
  expect(back?.getAttribute("href")).toBe("/providers");
});
