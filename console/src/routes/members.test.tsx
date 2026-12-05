// @vitest-environment jsdom
import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

describe("members", () => {
  // The roster is a plain table, so a screen reader announces each cell
  // with its column. Every header names its column scope, and the rows
  // keep the member's subject, name, email, and role.
  it("lists the roster under column headers that carry their scope", async () => {
    stubGateway({
      "/console/identity/providers": { providers: ["github"] },
      "/api/v1/admin/users": {
        users: [
          {
            id: "u-1",
            subject: "github|42",
            email: "ada@example.com",
            display_name: "Ada",
            role: "admin",
            role_source: "mapping",
            created_at: "2026-09-01T10:00:00Z",
          },
        ],
      },
    });
    openConsole("/members");

    const row = await screen.findByTestId("member-row");
    const headers = within(screen.getByRole("table")).getAllByRole("columnheader");
    expect(headers.map((th) => th.textContent)).toEqual([
      "Subject",
      "Name",
      "Email",
      "Role",
      "Resolved",
      "",
    ]);
    expect(headers.every((th) => th.getAttribute("scope") === "col")).toBe(true);

    expect(within(row).getByRole("button", { name: "github|42" })).toBeTruthy();
    expect(row.textContent).toContain("Ada");
    expect(row.textContent).toContain("ada@example.com");
    expect(within(row).getByTestId("member-role-cell").textContent).toBe("admin · mapped");
  });
});
