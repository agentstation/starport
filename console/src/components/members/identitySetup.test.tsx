// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

// Both people pages read a roster that exists only behind an identity
// provider. These tests hold the one rule identitySetup owns, on each page.
const PAGES = [
  { path: "/members", roster: "/api/v1/admin/users", noun: "members" },
  { path: "/teams", roster: "/api/v1/admin/teams", noun: "teams" },
] as const;

const REFUSED = () =>
  json({ error: { message: "Identity is not configured for this gateway" } }, 503);

function rosterCalls(roster: string): number {
  return vi
    .mocked(fetch)
    .mock.calls.filter(
      ([input]) => new URL(String(input), "http://localhost").pathname === roster,
    ).length;
}

describe.each(PAGES)("$path identity setup", ({ path, roster, noun }) => {
  // The loader used to read the roster before it asked for the providers,
  // so every visit to an unconfigured gateway drew a refused request.
  it("does not request the roster when no provider is configured", async () => {
    stubGateway({
      [roster]: REFUSED,
      "/console/identity/providers": { providers: [] },
    });
    openConsole(path);

    await screen.findByTestId("identity-required");
    expect(rosterCalls(roster)).toBe(0);
  });

  // A listed provider does not prove the gateway built the people plane.
  // Its 503 is the same setup state, not a failure to report.
  it("reads a 503 roster answer as the setup state", async () => {
    stubGateway({
      [roster]: REFUSED,
      "/console/identity/providers": { providers: ["github"] },
    });
    openConsole(path);

    const empty = await screen.findByTestId("identity-required");
    expect(empty.textContent).toContain("No identity provider is configured");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  // When the providers read itself fails the roster read never starts, so
  // the page used to hold its skeleton forever.
  it("names a failed providers read and offers a retry", async () => {
    let providersUp = false;
    stubGateway({
      [roster]: noun === "members" ? { users: [] } : { teams: [] },
      "/console/identity/providers": () =>
        providersUp ? json({ providers: ["github"] }) : json({}, 500),
    });
    openConsole(path);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Could not load the identity settings");

    providersUp = true;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(screen.queryByTestId("identity-required")).toBeNull();
  });

  // Any other roster failure is a failed read with a retry, never the old
  // "Failed to load" sentence.
  it("shows a failed roster read as QueryError", async () => {
    stubGateway({
      [roster]: () => json({ error: { message: "database is locked" } }, 500),
      "/console/identity/providers": { providers: ["github"] },
    });
    openConsole(path);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(`Could not load ${noun}`);
    expect(alert.textContent).toContain("database is locked");
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.queryByText(/Failed to load/)).toBeNull();
  });
});
