// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { setApiKey, type AuthMode } from "@/lib/api";

import { AuthModeControl } from "./AuthModeControl";

const gateway = vi.hoisted(() => ({
  mode: { mode: "required", source: "default", can_change: true } as AuthMode,
  applied: [] as string[],
  access: "write" as "none" | "read" | "write",
  fail: false,
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    readAuthMode: async () => {
      if (gateway.fail) throw new actual.ApiError(500, "synthetic failure", {});
      return gateway.mode;
    },
    getAdminAccess: async () => ({ admin_access: gateway.access }),
    setAuthMode: async (mode: AuthMode["mode"]) => {
      gateway.applied.push(mode);
      gateway.mode = { mode, source: "console", can_change: true };
      return gateway.mode;
    },
  };
});

// Node exposes an unavailable `localStorage` global that shadows the jsdom
// one, so the browser store the client reads is stubbed here, the same way
// src/lib/api.test.ts does.
function memoryStorage(): Storage {
  const entries = new Map<string, string>();
  return {
    get length() {
      return entries.size;
    },
    clear: () => entries.clear(),
    getItem: (key: string) => entries.get(key) ?? null,
    key: (index: number) => [...entries.keys()][index] ?? null,
    removeItem: (key: string) => void entries.delete(key),
    setItem: (key: string, value: string) => void entries.set(key, value),
  };
}

beforeEach(() => {
  gateway.mode = { mode: "required", source: "default", can_change: true };
  gateway.applied = [];
  gateway.access = "write";
  gateway.fail = false;
  vi.stubGlobal("localStorage", memoryStorage());
});

afterEach(cleanup);

function mount(): QueryClient {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  render(
    <QueryClientProvider client={client}>
      <AuthModeControl />
    </QueryClientProvider>,
  );
  return client;
}

function choice(label: string): HTMLElement {
  return screen.getByRole("radio", { name: label });
}

// Opening a gateway is the change a reader cannot undo by reloading, so the
// switch has to state the consequence and wait, not commit on the click.
test("turning authentication off confirms before it commits", async () => {
  mount();
  await waitFor(() => expect(choice("Open")).toBeTruthy());

  fireEvent.click(choice("Open"));

  expect(gateway.applied).toEqual([]);
  const dialog = screen.getByRole("dialog");
  expect(dialog.textContent).toContain("without a key");

  fireEvent.click(screen.getByRole("button", { name: "Turn authentication off" }));

  await waitFor(() => expect(gateway.applied).toEqual(["disabled"]));
  await waitFor(() => expect(choice("Open").getAttribute("aria-checked")).toBe("true"));
});

// Cancelling has to leave the gateway exactly as it was. A dialog that closed
// and applied anyway would be worse than no dialog.
test("cancelling leaves the mode alone", async () => {
  mount();
  await waitFor(() => expect(choice("Open")).toBeTruthy());

  fireEvent.click(choice("Open"));
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

  expect(gateway.applied).toEqual([]);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(choice("Require a key").getAttribute("aria-checked")).toBe("true");
});

// Locking the gateway from a browser that holds no key locks this console out
// of it. The reader has to learn that before the switch, not from the next
// screen full of 401s.
test("requiring a key names the lockout when this browser has none", async () => {
  gateway.mode = { mode: "disabled", source: "console", can_change: true };
  mount();
  await waitFor(() => expect(choice("Require a key")).toBeTruthy());

  fireEvent.click(choice("Require a key"));

  const dialog = screen.getByRole("dialog");
  expect(dialog.textContent).toContain("this browser has none saved");
  expect(dialog.textContent).toContain("locks");
});

test("a stored key changes what the confirmation promises", async () => {
  localStorage.setItem("starport.apiKey", "STARPORT_test");
  gateway.mode = { mode: "disabled", source: "console", can_change: true };
  mount();
  await waitFor(() => expect(choice("Require a key")).toBeTruthy());

  fireEvent.click(choice("Require a key"));

  const dialog = screen.getByRole("dialog");
  expect(dialog.textContent).toContain("the console keeps working");
});

// The gateway answers can_change per request, and the console has to render
// the refusal rather than a control that would fail. Showing the gateway's own
// reason is what keeps the two from disagreeing.
test("a mode fixed by the operator renders as locked with the reason", async () => {
  gateway.mode = {
    mode: "required",
    source: "flag",
    can_change: false,
    reason: "the authentication mode is fixed by a command line flag for this process",
  };
  mount();
  await waitFor(() => expect(choice("Open")).toBeTruthy());

  expect((choice("Open") as HTMLButtonElement).disabled).toBe(true);
  expect(screen.getByText(/fixed by a command line flag/)).toBeTruthy();

  fireEvent.click(choice("Open"));

  expect(screen.queryByRole("dialog")).toBeNull();
  expect(gateway.applied).toEqual([]);
});

// The gateway's can_change covers where the caller is, not what the caller
// holds. An auditor on this machine still reads the switch without the power
// to move it, so the console draws it locked and says why.
test("an auditor reads the switch and cannot move it", async () => {
  localStorage.setItem("starport.apiKey", "STARPORT_test");
  gateway.access = "read";
  mount();
  await waitFor(() => expect(screen.getByText(/auditor role reads the switch/)).toBeTruthy());

  expect((choice("Open") as HTMLButtonElement).disabled).toBe(true);
  fireEvent.click(choice("Open"));

  expect(screen.queryByRole("dialog")).toBeNull();
  expect(gateway.applied).toEqual([]);
});

// The access answer belongs to the credential that asked. A writer's key
// saved in the same tab after an auditor's reads its own answer, with no
// reload and no refetch of the auditor's record.
test("a new credential reads its own admin access", async () => {
  localStorage.setItem("starport.apiKey", "STARPORT_auditor");
  gateway.access = "read";
  mount();
  await waitFor(() => expect(screen.getByText(/auditor role reads the switch/)).toBeTruthy());

  gateway.access = "write";
  act(() => setApiKey("STARPORT_admin"));

  await waitFor(() => expect((choice("Open") as HTMLButtonElement).disabled).toBe(false));
  expect(screen.queryByText(/auditor role reads the switch/)).toBeNull();
});

// A failed read is a failure, not a gateway that has no mode: the section
// names the read that failed and offers the retry.
test("a failed mode read names the failure and retries, never reads as no mode", async () => {
  gateway.fail = true;
  mount();

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toMatch(/Could not load the authentication mode/);
  expect(screen.queryByText(/did not report an authentication mode/)).toBeNull();

  gateway.fail = false;
  fireEvent.click(screen.getByRole("button", { name: /Try again/ }));
  await waitFor(() => expect(choice("Require a key")).toBeTruthy());
});

// A refetch that fails after the mode was read keeps the switch: the reader
// still has a true answer on screen, and the gateway refuses a stale write.
test("a failed refetch keeps the switch the first read drew", async () => {
  const client = mount();
  await waitFor(() => expect(choice("Require a key")).toBeTruthy());

  gateway.fail = true;
  await act(() => client.refetchQueries({ queryKey: ["auth-mode"] }));
  // The query client batches its render notice on a timer; let it land.
  await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  expect(client.getQueryState(["auth-mode"])?.status).toBe("error");

  expect(choice("Require a key").getAttribute("aria-checked")).toBe("true");
  expect(screen.queryByText(/Could not load the authentication mode/)).toBeNull();
});
