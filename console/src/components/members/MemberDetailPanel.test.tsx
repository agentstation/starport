// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import type { Member } from "@/lib/api";

import { MemberDetailPanel } from "./MemberDetailPanel";

// The panel is the operator's view of one member: the direct grants it can
// edit and the reachable-accounts answer the gateway computes. These tests
// hold it to what actually travels for a grant and to rendering both lists
// as the gateway's, not the browser's.
const gateway = vi.hoisted(() => ({
  granted: [] as unknown[],
  removed: [] as unknown[],
  roles: [] as unknown[],
  access: "write" as "none" | "read" | "write",
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    listMemberGrants: async () => [{ account_id: "acct-direct", user_id: "u-1" }],
    listReachableAccounts: async () => ["acct-direct", "acct-team"],
    listAccounts: async () => [
      { id: "acct-direct" },
      { id: "acct-team" },
      { id: "acct-new", name: "New account" },
    ],
    createAccountGrant: async (body: unknown) => {
      gateway.granted.push(body);
      return body;
    },
    deleteAccountGrant: async (grant: unknown) => {
      gateway.removed.push(grant);
      return {};
    },
    setMemberRole: async (userId: string, role: string) => {
      gateway.roles.push({ userId, role });
      return {};
    },
    getAdminAccess: async () => ({ admin_access: gateway.access }),
  };
});

beforeEach(() => {
  gateway.granted = [];
  gateway.removed = [];
  gateway.roles = [];
  gateway.access = "write";
});

afterEach(() => {
  cleanup();
  document.cookie = "starport_session_present=; max-age=0; path=/";
});

function mount(member: Member = { id: "u-1", subject: "google:1", email: "ada@example.com" }) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <MemberDetailPanel member={member} onClose={() => {}} />
    </QueryClientProvider>,
  );
}

// The reachable list is the gateway's fold of direct and team grants: the
// team-granted account shows even though no direct grant names it.
test("shows the reachable accounts the gateway resolved", async () => {
  mount();

  const reachable = await screen.findAllByTestId("reachable-account-row");
  expect(reachable.map((row) => row.textContent)).toEqual([
    "acct-direct",
    "acct-team",
  ]);
  expect(screen.getAllByTestId("member-grant-row")).toHaveLength(1);
});

// Granting sends exactly one row: the chosen account and this member.
test("grants an account to the member", async () => {
  mount();

  // The account list arrives from the gateway; the option must exist
  // before the choice can land on it.
  await screen.findByRole("option", { name: "New account" });
  fireEvent.change(screen.getByRole("combobox", { name: "Account to grant" }), {
    target: { value: "acct-new" },
  });
  fireEvent.click(screen.getByText("Grant"));

  await waitFor(() => expect(gateway.granted).toHaveLength(1));
  expect(gateway.granted).toEqual([
    { account_id: "acct-new", user_id: "u-1" },
  ]);
});

// Removing a direct grant names the whole row: the account and the member.
// The write travels only after the dialog that names both confirms it.
test("removes a direct grant only after the operator confirms", async () => {
  mount();

  fireEvent.click(
    await screen.findByRole("button", {
      name: "Remove the acct-direct grant",
    }),
  );
  const dialog = await screen.findByRole("dialog", { name: "Remove grant" });
  expect(within(dialog).getByText("acct-direct")).toBeTruthy();
  expect(gateway.removed).toEqual([]);

  fireEvent.click(within(dialog).getByRole("button", { name: "Remove grant" }));

  await waitFor(() =>
    expect(gateway.removed).toEqual([
      { account_id: "acct-direct", user_id: "u-1" },
    ]),
  );
});

// A role change sends the one chosen role for this member, and only after
// the admin saves it.
test("sets the member role an admin chooses", async () => {
  mount();

  const role = screen.getByRole("combobox", { name: "Member role" });
  expect((role as HTMLSelectElement).value).toBe("member");
  const save = screen.getByRole("button", { name: "Save role" });
  expect((save as HTMLButtonElement).disabled).toBe(true);

  fireEvent.change(role, { target: { value: "auditor" } });
  fireEvent.click(save);

  await waitFor(() => expect(gateway.roles).toHaveLength(1));
  expect(gateway.roles).toEqual([{ userId: "u-1", role: "auditor" }]);
});

// The operator's identity-provider mapping owns a mapped role. The console
// names that owner and offers no change the next authentication would undo.
test("names the mapping and offers no change for a mapped role", () => {
  mount({
    id: "u-1",
    subject: "google:1",
    role: "admin",
    role_source: "mapping",
  });

  const role = screen.getByRole("combobox", { name: "Member role" });
  expect((role as HTMLSelectElement).value).toBe("admin");
  expect((role as HTMLSelectElement).disabled).toBe(true);
  expect(screen.queryByRole("button", { name: "Save role" })).toBeNull();
  expect(screen.getByTestId("member-role").textContent).toContain(
    "STARPORT_IDENTITY_ROLES_*",
  );
});

// An auditor reads the role and the grants and holds no control that would
// change either.
test("shows an auditor the role and no mutation control", async () => {
  gateway.access = "read";
  document.cookie = "starport_session_present=1; path=/";
  mount({ id: "u-1", subject: "google:1", role: "auditor", role_source: "console" });

  await waitFor(() =>
    expect(screen.queryByRole("combobox", { name: "Member role" })).toBeNull(),
  );
  expect(screen.getByTestId("member-role").textContent).toContain("auditor");
  expect(screen.queryByRole("button", { name: "Save role" })).toBeNull();
  await screen.findAllByTestId("member-grant-row");
  expect(screen.queryByRole("combobox", { name: "Account to grant" })).toBeNull();
  expect(
    screen.queryByRole("button", { name: "Remove the acct-direct grant" }),
  ).toBeNull();
});
