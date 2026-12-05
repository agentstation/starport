// @vitest-environment jsdom
import { fireEvent, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const ACCOUNTS = {
  accounts: [
    { id: "default", name: "Default" },
    { id: "acme", name: "Acme" },
  ],
};

function deleteCalls(): string[] {
  return vi
    .mocked(fetch)
    .mock.calls.filter(([, init]) => init?.method === "DELETE")
    .map(([input]) => new URL(String(input), "http://localhost").pathname);
}

describe("accounts", () => {
  // The gateway refuses a delete while the account still holds keys. The
  // dialog names the count up front, and the refusal lands in the dialog
  // instead of a toast, so the operator reads the next step where they are.
  it("names the keys an account holds and keeps the refusal in the dialog", async () => {
    stubGateway({
      "/api/v1/admin/accounts": ACCOUNTS,
      "/api/v1/admin/keys": {
        keys: [
          { id: "k-1", name: "ci", account_id: "acme" },
          { id: "k-2", name: "dev", account_id: "acme" },
        ],
      },
      "/api/v1/admin/accounts/acme": () =>
        json(
          {
            error: {
              message:
                "This account still holds gateway API keys; delete or reassign them first",
            },
          },
          409,
        ),
    });
    openConsole("/accounts");

    fireEvent.click(
      await screen.findByRole("button", { name: "Delete the acme account" }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Delete account" });
    expect(dialog.textContent).toContain("It holds 2 gateway API keys.");
    expect(deleteCalls()).toEqual([]);

    fireEvent.click(within(dialog).getByRole("button", { name: "Delete account" }));

    await within(dialog).findByText(/still holds gateway API keys/);
    expect(deleteCalls()).toEqual(["/api/v1/admin/accounts/acme"]);
    expect(screen.getByRole("dialog", { name: "Delete account" })).toBeTruthy();
  });

  // A phone holds about 358px of table. The raw table this page used to draw
  // clipped its columns behind a scrollbar; the dense table drops them by
  // priority and keeps the account and its actions.
  it("drops columns by priority on a phone and keeps the row actions", async () => {
    stubGateway({ "/api/v1/admin/accounts": ACCOUNTS, "/api/v1/admin/keys": { keys: [] } });
    const phone = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
      width: 358, height: 0, top: 0, left: 0, right: 358, bottom: 0, x: 0, y: 0, toJSON: () => ({}),
    });
    openConsole("/accounts");

    await screen.findByRole("button", { name: "Delete the acme account" });
    const headers = screen.getAllByRole("columnheader").map((header) => header.textContent);
    expect(headers).toContain("Account");
    for (const dropped of ["Name", "Credentials", "Limits", "Keys"]) {
      expect(headers).not.toContain(dropped);
    }
    expect(screen.getAllByTestId("account-row")).toHaveLength(2);
    phone.mockRestore();
  });

  // A short account ID such as "acme" made a 29px wide link. The ID control
  // is 24px square at least, 44px below md, and its text starts at the left
  // edge so a short ID still lines up with a long one.
  it("gives a short account ID a full-size target", async () => {
    stubGateway({ "/api/v1/admin/accounts": ACCOUNTS, "/api/v1/admin/keys": { keys: [] } });
    openConsole("/accounts");

    const id = await screen.findByRole("button", { name: "acme" });
    for (const size of ["min-h-6", "min-w-6", "max-md:min-h-11", "max-md:min-w-11", "text-left"]) {
      expect(id.className.split(" "), size).toContain(size);
    }
  });
});
