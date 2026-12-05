// @vitest-environment jsdom
import { screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { queries } from "@/lib/queries";
import { openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const RECORD = {
  id: 7,
  time: "2026-09-01T10:00:00Z",
  actor: "key:ci-deployer",
  action: "key.create",
  subject: "key_7",
  outcome: "ok",
  request_id: "req-42",
};

function auditUrls(): string[] {
  return vi
    .mocked(fetch)
    .mock.calls.map(([input]) => String(input))
    .filter((url) => new URL(url, "http://console.test").pathname === "/api/v1/admin/audit");
}

describe("audit log", () => {
  // The filters sit in the query key, so a changed action is a different
  // listing, and the same filters reach the gateway as parameters.
  it("carries the action filter into the query key and the request", async () => {
    stubGateway({ "/api/v1/admin/audit": { data: [RECORD] } });
    openConsole("/audit?action=key.create&range=all");

    await screen.findByTestId("audit-row");
    const url = new URL(auditUrls()[0] ?? "", "http://console.test");
    expect(url.searchParams.get("action")).toBe("key.create");
    expect(url.searchParams.get("since")).toBeNull();

    const key = queries.audit({ action: "key.create", limit: 100 }).queryKey;
    expect(key).toEqual(["audit", { action: "key.create", limit: 100 }]);
  });

  // A record's request is the join to the usage page, so the link carries
  // the id and the window that keeps the row reachable.
  it("links each record to its request on the usage page", async () => {
    stubGateway({ "/api/v1/admin/audit": { data: [RECORD] } });
    openConsole("/audit?range=all");

    const link = await screen.findByRole("link", { name: "req-42" });
    const href = link.getAttribute("href") ?? "";
    expect(href.startsWith("/usage?")).toBe(true);
    expect(new URL(href, "http://console.test").searchParams.get("request")).toBe("req-42");
  });

  // The actor reads as a name and the outcome as a state, not as the raw
  // enum and subject the store holds.
  it("names the actor and states the outcome", async () => {
    stubGateway({ "/api/v1/admin/audit": { data: [RECORD] } });
    openConsole("/audit?range=all");

    await screen.findByText("ci-deployer");
    expect(screen.queryByText("key:ci-deployer")).toBeNull();
    expect(screen.getByText("ok")).toBeTruthy();
  });

  // The chain walk is a state on the page: verified, or broken at the first
  // seq that fails, with the reason beside it.
  it("states whether the hash chain holds", async () => {
    stubGateway({
      "/api/v1/admin/audit": { data: [RECORD] },
      "/api/v1/admin/audit/verify": { ok: true, checked: 1, first_seq: 1, last_seq: 1 },
    });
    openConsole("/audit?range=all");
    await screen.findByText("Chain verified");
    await resetGateway();

    stubGateway({
      "/api/v1/admin/audit": { data: [RECORD] },
      "/api/v1/admin/audit/verify": {
        ok: false,
        checked: 2,
        broken_seq: 2,
        reason: "hash does not match the record content",
      },
    });
    openConsole("/audit?range=all");
    await screen.findByText("Chain broken at seq 2");
    expect(screen.getByRole("alert").textContent).toContain("hash does not match the record content");
  });

  // The export bounds the chained records by the page's window alone, so
  // the file stays a contiguous run of the chain.
  it("exports the window's chained records as NDJSON", async () => {
    const createObjectURL = vi.fn(() => "blob:starport/audit");
    Object.assign(URL, { createObjectURL, revokeObjectURL: vi.fn() });
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
    stubGateway({
      "/api/v1/admin/audit": { data: [RECORD] },
      "/api/v1/admin/audit/export": () =>
        new Response(`{"seq":1}\n`, { headers: { "Content-Type": "application/x-ndjson" } }),
    });
    openConsole("/audit?action=key.create&until=2026-09-02T00:00:00.000Z");

    const button = await screen.findByRole("button", { name: "Export NDJSON" });
    button.click();
    await waitFor(() => expect(click).toHaveBeenCalledTimes(1));
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    const exported = vi
      .mocked(fetch)
      .mock.calls.map(([input]) => new URL(String(input), "http://console.test"))
      .find((url) => url.pathname === "/api/v1/admin/audit/export");
    expect(exported?.searchParams.get("to")).toBe("2026-09-02T00:00:00.000Z");
    expect(exported?.searchParams.get("from")).not.toBeNull();
    expect(exported?.searchParams.get("action")).toBeNull();
  });

  // The upper bound is the shared DateField button, not a native date
  // input, and the visible "Until" label names it.
  it("edits the upper bound with a labeled DateField", async () => {
    stubGateway({ "/api/v1/admin/audit": { data: [RECORD] } });
    openConsole("/audit?until=2026-09-02T00:00:00.000Z");

    await screen.findByTestId("audit-row");
    const until = screen.getByRole("button", { name: /^Until/ });
    expect(until.id).toBe("audit-until");
    expect(until.textContent).not.toContain("Now");
    const url = new URL(auditUrls()[0] ?? "", "http://console.test");
    expect(url.searchParams.get("until")).toBe("2026-09-02T00:00:00.000Z");
  });

  // An empty bounded window says what it covered and offers the wider one.
  it("offers a wider range when the window is empty", async () => {
    stubGateway({ "/api/v1/admin/audit": { data: [] } });
    openConsole("/audit");

    await screen.findByText("Nothing was recorded in the last 30 days.");
    await waitFor(() => expect(screen.getByRole("button", { name: "Show all time" })).toBeTruthy());
    const url = new URL(auditUrls()[0] ?? "", "http://console.test");
    expect(url.searchParams.get("since")).not.toBeNull();
  });

  // C32: the actor and request controls in a row are 24 px tall at desktop
  // and 44 px below md. Negative block margins keep the hit area inside the
  // row, so the row height does not grow. jsdom has no layout, so this
  // holds the class contract; the 1440 and 390 captures prove the size.
  it("gives the actor and request controls in a row a 24 px hit area, 44 px below md", async () => {
    stubGateway({ "/api/v1/admin/audit": { data: [RECORD] } });
    openConsole("/audit?range=all");

    const request = await screen.findByRole("link", { name: "req-42" });
    const actor = screen.getByText("ci-deployer").closest("[tabindex]");
    for (const control of [request, actor]) {
      const classes = control?.className.split(/\s+/) ?? [];
      expect(classes).toEqual(expect.arrayContaining(["min-h-6", "-my-0.5", "max-md:min-h-11", "max-md:-my-2.5"]));
    }
  });
});
