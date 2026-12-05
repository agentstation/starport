// @vitest-environment jsdom
import { screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const MODEL = {
  id: "acme/test-model-one",
  name: "Test Model One",
  offerings: [
    {
      provider: "acme",
      provider_model_id: "test-model-one",
      pricing: { prompt: "0.000001", completion: "0.000002" },
    },
  ],
};

// A failed catalog read says nothing about whether the catalog holds the
// model. The page names the failure and offers a retry; "not in the catalog"
// is only for a read that answered without the model.
test("a model detail whose catalog read fails shows the failure, not a missing model", async () => {
  stubGateway({
    "/api/v1/models": () => json({ error: { message: "catalog unavailable" } }, 500),
  });
  openConsole(`/models/${encodeURIComponent(MODEL.id)}`);

  const alert = await screen.findByRole("alert", {}, { timeout: 5000 });
  expect(alert.textContent).toContain("Could not load this model");
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(screen.queryByText("This model is not in the current catalog snapshot.")).toBeNull();
});

test("a model detail the catalog does not hold says so", async () => {
  stubGateway({ "/api/v1/models": { data: [MODEL] } });
  openConsole("/models/acme%2Fnot-a-model");

  expect(await screen.findByText(/No model at this address/, {}, { timeout: 5000 })).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

// Open in chat is the page's primary (accent) action only when a provider
// with a usable credential serves the model; otherwise it is secondary.
test("Open in chat is secondary when no credential can serve the model", async () => {
  stubGateway({
    "/api/v1/models": { data: [MODEL] },
    "/api/v1/admin/providers": {
      providers: [
        {
          provider_id: "acme",
          operator_credential: { state: "not_configured", usable: false },
          shared_credentials: 0,
          offerings: [{ provider_model_id: "test-model-one", state: "healthy" }],
        },
      ],
    },
  });
  openConsole(`/models/${encodeURIComponent(MODEL.id)}`);

  const open = await screen.findByTestId("open-in-chat", {}, { timeout: 5000 });
  expect(open.className).not.toContain("bg-primary");
  // No credential means no request tested the circuit.
  expect((await screen.findByTestId("offering-circuit")).textContent).toBe("Not checked");
});

test("Open in chat is the primary action when a usable credential serves the model", async () => {
  stubGateway({
    "/api/v1/models": { data: [MODEL] },
    "/api/v1/admin/providers": {
      providers: [
        {
          provider_id: "acme",
          operator_credential: { state: "ready", usable: true },
          offerings: [{ provider_model_id: "test-model-one", state: "healthy" }],
        },
      ],
    },
  });
  openConsole(`/models/${encodeURIComponent(MODEL.id)}`);

  expect((await screen.findByTestId("offering-circuit", {}, { timeout: 5000 })).textContent).toBe("Healthy");
  expect(screen.getByTestId("open-in-chat").className).toContain("bg-primary");
});

// logoReads lists the logo route reads the page made.
function logoReads(): string[] {
  return vi
    .mocked(fetch)
    .mock.calls.map(([input]) => new URL(String(input), "http://localhost").pathname)
    .filter((path) => path.startsWith("/api/v1/logos/"));
}

// The model record names its author without a logo answer, so the page
// takes has_logo from the authors list. An author with no mark draws its
// initials with no request that the logo route would answer with 404.
test("the model header draws an author with no mark as initials, with no logo request", async () => {
  stubGateway({
    "/api/v1/models": { data: [{ ...MODEL, authors: [{ id: "quiet-labs-detail", name: "Quiet Labs" }] }] },
    "/api/v1/authors": { authors: [{ id: "quiet-labs-detail", name: "Quiet Labs", has_logo: false }] },
  });
  openConsole(`/models/${encodeURIComponent(MODEL.id)}`);

  const initials = await screen.findByTestId("entity-initials", {}, { timeout: 5000 });
  expect(initials.textContent).toBe("QL");
  expect(logoReads()).toEqual([]);
});

// The logo route serves a bundled mark by id before it reads the catalog, so
// an author that the list does not name can still have a mark.
test("the model header asks the logo route for an author the list does not name", async () => {
  stubGateway({
    "/api/v1/models": { data: [{ ...MODEL, authors: [{ id: "unlisted-labs-detail", name: "Unlisted Labs" }] }] },
    "/api/v1/authors": { authors: [] },
  });
  openConsole(`/models/${encodeURIComponent(MODEL.id)}`);

  await screen.findByText("Test Model One", {}, { timeout: 5000 });
  await vi.waitFor(() =>
    expect(logoReads()).toEqual(["/api/v1/logos/authors/unlisted-labs-detail.svg"]),
  );
});
