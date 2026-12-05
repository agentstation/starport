// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import type { ProviderRuntimeStatus } from "@/lib/api";

import { ProviderCredentialCard } from "./ProviderCredentialCard";

// The card's contract is one glanceable answer — who pays — with everything
// else behind Manage. These tests hold it to that: the configured states name
// their payer in a sentence, the empty state teaches the three ways to make a
// payer exist, and the drawer separates the operator's shared sources from the
// account's own.

vi.mock("@tanstack/react-router", () => ({
  Link: ({
    to,
    children,
    ...rest
  }: { to: string; children?: ReactNode } & Record<string, unknown>) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
}));

const gateway = vi.hoisted(() => ({
  stored: [] as {
    id: string;
    label?: string;
    has_credentials: boolean;
    created_at: string;
  }[],
  locked: false,
  failing: false,
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    listSharedCredentials: async (provider: string) => {
      if (gateway.locked) {
        throw new actual.ApiError(401, "admin scope required", null);
      }
      if (gateway.failing) {
        throw new actual.ApiError(500, "shared store unavailable", null);
      }
      return gateway.stored.map((entry) => ({ provider, ...entry }));
    },
    listAccounts: async () => {
      if (gateway.locked) {
        throw new actual.ApiError(401, "admin scope required", null);
      }
      return [{ id: "acme", name: "Acme", active: true }];
    },
  };
});

beforeEach(() => {
  gateway.stored = [];
  gateway.locked = false;
  gateway.failing = false;
});

afterEach(cleanup);

// mount renders the card for groq. sharedCredentials is the runtime status
// count of stored shared credentials; null leaves the field out, which is
// what the gateway sends when it cannot read the shared plane.
function mount(
  credential: ProviderRuntimeStatus["operator_credential"],
  sharedCredentials: number | null = 0,
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <ProviderCredentialCard
        providerId="groq"
        name="Groq"
        status={{
          operator_credential: credential,
          ...(sharedCredentials === null ? {} : { shared_credentials: sharedCredentials }),
        }}
        fields={[{ id: "api_key", kind: "secret", required: true }]}
      />
    </QueryClientProvider>,
  );
}

test("a usable environment credential is named as the payer", async () => {
  mount({ state: "ready", usable: true });

  await waitFor(() =>
    expect(
      screen.getByText(/Paid by the shared environment credential/),
    ).toBeTruthy(),
  );
  expect(screen.getByText("GROQ_API_KEY")).toBeTruthy();
  expect(screen.getByText("Active")).toBeTruthy();
});

test("a stored shared credential pays when the environment does not", async () => {
  gateway.stored = [
    {
      id: "shared-1",
      label: "team-a",
      has_credentials: true,
      created_at: "2026-08-25T00:00:00Z",
    },
  ];
  mount({ state: "not_configured", usable: false }, 1);

  await waitFor(() =>
    expect(
      screen.getByText(/Paid by the shared credential stored on this gateway/),
    ).toBeTruthy(),
  );
  // A provider can hold several shared credentials, so the payer line names
  // the one requests reach first.
  expect(screen.getByText("team-a")).toBeTruthy();
});

// The empty state is the setup lesson. It teaches all three sources and leads
// with the one this screen can finish, and it never sends anyone to the keys
// page: a gateway API key identifies a caller and cannot pay a provider.
test("an unpaid provider teaches the three sources without a keys link", async () => {
  const { container } = mount({ state: "not_configured", usable: false });

  await waitFor(() =>
    expect(screen.getByText(/Nothing pays Groq yet/)).toBeTruthy(),
  );
  expect(screen.getByText("Set shared credential")).toBeTruthy();
  expect(screen.getByText("STARPORT_GROQ_API_KEY")).toBeTruthy();
  expect(container.querySelector('a[href="/keys"]')).toBeNull();
  expect(container.querySelector('a[href="/accounts"]')).toBeTruthy();
});

// D6. The card follows the console's one credential rule
// (lib/providerCredential.ts). When the gateway could not read the shared
// plane, the card cannot tell whether a credential pays, so it says Unknown
// and does not teach an unpaid provider. An empty or failed credential list
// does not turn that into "nothing pays".
test("an unread shared plane reads Unknown, not unpaid", async () => {
  mount({ state: "not_configured", usable: false }, null);

  await waitFor(() => expect(screen.getByText("Unknown")).toBeTruthy());
  expect(screen.getByText("Unknown").getAttribute("title")).toMatch(
    /could not read the shared credentials/,
  );
  expect(screen.getByText(/cannot tell if a credential pays Groq/)).toBeTruthy();
  expect(screen.queryByText(/Nothing pays/)).toBeNull();
  expect(screen.queryByText("Set shared credential")).toBeNull();
});

test("an unread shared plane reads Unknown when the credential list fails too", async () => {
  gateway.failing = true;
  mount({ state: "not_configured", usable: false }, null);

  await waitFor(() => expect(screen.getByText("Unknown")).toBeTruthy());
  expect(screen.queryByText(/Nothing pays/)).toBeNull();
});

// The runtime status counts a stored shared credential, so a failed list
// read does not make the card claim that nothing pays.
test("a counted shared credential pays even when the credential list fails", async () => {
  gateway.failing = true;
  mount({ state: "not_configured", usable: false }, 1);

  await waitFor(() =>
    expect(
      screen.getByText(/Paid by the shared credential stored on this gateway/),
    ).toBeTruthy(),
  );
  expect(screen.queryByText(/Nothing pays/)).toBeNull();
});

// Who is reading is inferred, not asked: the stored-credential read needs the
// admin scope, so a locked answer means an account-side reader, who gets a
// pointer to their own credential instead of controls that would 403.
test("a reader without the admin scope is sent to their own credential", async () => {
  gateway.locked = true;
  mount({ state: "not_configured", usable: false });

  await waitFor(() =>
    expect(
      screen.getByText(/Shared credentials are applied by an operator/),
    ).toBeTruthy(),
  );
  expect(screen.queryByText("Set shared credential")).toBeNull();
});

// The status count says a shared credential is stored, but grants decide
// which accounts it serves, so a reader without the admin scope still gets
// the pointer to their own credential, not an Active payer line.
test("a reader without the admin scope is sent to their own credential when a shared one is counted", async () => {
  gateway.locked = true;
  mount({ state: "not_configured", usable: false }, 1);

  await waitFor(() =>
    expect(
      screen.getByText(/Shared credentials are applied by an operator/),
    ).toBeTruthy(),
  );
  expect(screen.queryByText("Active")).toBeNull();
});

test("the manage drawer separates shared sources from the account's own", async () => {
  gateway.stored = [
    { id: "shared-1", has_credentials: true, created_at: "2026-08-25T00:00:00Z" },
  ];
  const { container } = mount({ state: "ready", usable: true });

  await waitFor(() => expect(screen.getByText("manage…")).toBeTruthy());
  fireEvent.click(screen.getByText("manage…"));

  await waitFor(() =>
    expect(screen.getByRole("heading", { name: "Shared" })).toBeTruthy(),
  );
  expect(screen.getByRole("heading", { name: "Accounts" })).toBeTruthy();
  expect(screen.getByRole("heading", { name: "Environment" })).toBeTruthy();
  expect(screen.getByRole("heading", { name: "Stored" })).toBeTruthy();
  // The environment credential is usable, so the stored one is shadowed.
  expect(screen.getByText("Applied")).toBeTruthy();
  // The account word on this screen is never BYOK; that word is taught on
  // the accounts screen.
  expect(container.textContent?.toLowerCase()).not.toContain("byok");
});

// D6. Account grants decide which accounts a shared credential serves, so the
// drawer does not say that every account can use it.
test("the drawer says a grant decides which accounts use the shared credentials", async () => {
  mount({ state: "ready", usable: true });

  await waitFor(() => expect(screen.getByText("manage…")).toBeTruthy());
  fireEvent.click(screen.getByText("manage…"));

  expect(
    await screen.findByText("The operator’s credentials. Accounts that a grant allows can use them."),
  ).toBeTruthy();
  expect(screen.queryByText(/Every account.s requests can use them/)).toBeNull();
});
