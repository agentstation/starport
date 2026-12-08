// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const RECORD = {
  request_id: "req-1",
  key_id: "key-a",
  timestamp: "2026-09-01T10:00:00Z",
  protocol: "openai",
  operation: "chat",
  model_requested: "openai/gpt-5",
  model_used: "openai/gpt-5",
  provider: "openai",
  status: "error",
  status_code: 400,
  latency_ms: 12,
  cache_status: "HIT",
  cache_semantic: true,
  cache_similarity: 0.93,
  guardrail_verdict: "refuse",
  guardrail_check: "prompt-injection",
};

function exportUrls(): URL[] {
  return vi
    .mocked(fetch)
    .mock.calls.map(([input]) => String(input))
    .filter((url) => url.includes("/activity/export"))
    .map((url) => new URL(url, "http://console.test"));
}

function stubDownload() {
  const createObjectURL = vi.fn(() => "blob:starport/export");
  const revokeObjectURL = vi.fn();
  Object.assign(URL, { createObjectURL, revokeObjectURL });
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, "click")
    .mockImplementation(() => undefined);
  return { createObjectURL, revokeObjectURL, click };
}

describe("usage page", () => {
  // The export streams the rows the listing shows: the admin route, the
  // active filters, and the format, fetched under the held credential and
  // handed to the browser as a file.
  it("exports the filtered listing as NDJSON through the admin export route", async () => {
    stubGateway({
      "/api/v1/admin/activity": { data: [RECORD] },
      "/api/v1/admin/activity/export": (url: URL) =>
        new Response(url.searchParams.get("format") === "csv" ? "request_id\nreq-1\n" : '{"request_id":"req-1"}\n'),
    });
    const download = stubDownload();
    openConsole("/usage?status=error&range=all");

    // The control waits for the listing, so a download never races its rows.
    await screen.findByText(/requests · all keys/);
    const button = screen.getByRole("button", { name: "Export NDJSON" });
    fireEvent.click(button);

    await waitFor(() => expect(download.click).toHaveBeenCalledTimes(1));
    const url = exportUrls()[0];
    expect(url?.pathname).toBe("/api/v1/admin/activity/export");
    expect(url?.searchParams.get("format")).toBe("ndjson");
    expect(url?.searchParams.get("status")).toBe("error");
    expect(url?.searchParams.get("limit")).toBeNull();
    expect(download.createObjectURL).toHaveBeenCalledTimes(1);
    expect(download.revokeObjectURL).toHaveBeenCalledWith("blob:starport/export");
    download.click.mockRestore();
  });

  // A guardrail verdict is a facet of the listing: the select carries it
  // beside the statuses, the row names it, and the gateway filters on it.
  it("reads the guardrail facet from the address and names the verdict on the row", async () => {
    stubGateway({ "/api/v1/admin/activity": { data: [RECORD] } });
    openConsole("/usage?guardrail=refuse&range=all");

    await screen.findByText(/requests · all keys/);
    const row = screen.getAllByTestId("usage-row")[0];
    expect(row?.textContent).toContain("refused");
    expect(row?.textContent).toContain("semantic");
    const select = screen.getByLabelText("Filter by status") as HTMLSelectElement;
    expect(select.value).toBe("guardrail:refuse");

    const listing = vi
      .mocked(fetch)
      .mock.calls.map(([input]) => new URL(String(input), "http://console.test"))
      .find((url) => url.pathname === "/api/v1/admin/activity" && url.searchParams.get("guardrail"));
    expect(listing?.searchParams.get("guardrail")).toBe("refuse");
  });

  // The two enforcement rejections read as what they are, not as a bare
  // "error", and a missing cost names its reason in full on hover.
  it("names a rate-limit rejection and the reason a cost is missing", async () => {
    stubGateway({
      "/api/v1/admin/activity": {
        data: [
          {
            ...RECORD,
            status_code: 429,
            error_class: "rate_limited",
            guardrail_verdict: undefined,
            cost_unavailable_reason: "unpriced_model",
          },
        ],
      },
    });
    openConsole("/usage?range=all");

    const row = (await screen.findAllByTestId("usage-row"))[0];
    expect(row?.textContent).toContain("rate limited");
    const status = row?.querySelector('[title^="rate limited"]');
    expect(status?.getAttribute("title")).toBe("rate limited: rate limited · HTTP 429");
    const cost = row?.querySelector('[title^="Cost unavailable"]');
    expect(cost?.getAttribute("title")).toMatch(/^Cost unavailable: \S/);
  });

  // The provider can state its own cost for a call. The detail sheet shows it
  // under its own label beside the Starport cost, and a record without one
  // shows no row rather than a dash that reads as a missing bill.
  it("shows the provider-reported cost beside the cost in the request detail", async () => {
    stubGateway({
      "/api/v1/admin/activity": {
        data: [
          { ...RECORD, status: "ok", status_code: 200, cost: { nano_usd: 347500, currency: "USD" },
            provider_reported_cost: { nano_usd: 500000, currency: "USD" } },
          { ...RECORD, request_id: "req-2", status: "ok", status_code: 200,
            cost: { nano_usd: 347500, currency: "USD" } },
        ],
      },
    });
    openConsole("/usage?range=all&selected=req-1");

    const detail = within(await screen.findByRole("dialog"));
    const label = await detail.findByText("Provider-reported cost");
    expect(label.tagName).toBe("DT");
    expect(label.nextElementSibling?.textContent).toBe("$0.0005 USD");
    expect(detail.getByText("Cost").tagName).toBe("DT");
  });

  it("shows no provider-reported cost row when the provider stated none", async () => {
    stubGateway({
      "/api/v1/admin/activity": {
        data: [{ ...RECORD, status: "ok", status_code: 200, cost: { nano_usd: 347500, currency: "USD" } }],
      },
    });
    openConsole("/usage?range=all&selected=req-1");

    const detail = within(await screen.findByRole("dialog"));
    expect(detail.getByText("Cost").tagName).toBe("DT");
    expect(detail.queryByText("Provider-reported cost")).toBeNull();
  });

  // The listing waits on the scope probe. A probe that failed used to hold
  // the skeleton forever; now the page names the failure and retries both.
  it("names a failed scope probe and recovers on retry", async () => {
    let up = false;
    stubGateway({
      "/api/v1/admin/activity": () =>
        up ? json({ data: [RECORD] }) : json({ error: { message: "database is locked" } }, 500),
    });
    openConsole("/usage?range=all");

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Could not load usage");
    expect(alert.textContent).toContain("database is locked");
    // A failed read is not an empty window: no count, and nothing to export.
    expect(screen.queryByText(/requests ·/)).toBeNull();
    expect(screen.getByRole("button", { name: "Export CSV" }).hasAttribute("disabled")).toBe(true);

    up = true;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await screen.findByText(/requests · all keys/);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getAllByTestId("usage-row")).toHaveLength(1);
    // While the scope is unknown the retry asks the probe alone. The admin
    // caller's own-key log is never read in its place.
    const ownReads = vi
      .mocked(fetch)
      .mock.calls.filter(
        ([input]) => new URL(String(input), "http://localhost").pathname === "/api/v1/activity",
      );
    expect(ownReads).toHaveLength(0);
  });

  // A listing that fails after the probe answered is a failed read with a
  // retry, never the old "Failed to load" sentence.
  it("shows a failed listing as QueryError", async () => {
    stubGateway({
      "/api/v1/admin/activity": (url: URL) =>
        url.searchParams.get("limit") === "1"
          ? json({ data: [] })
          : json({ error: { message: "upstream store timed out" } }, 500),
    });
    openConsole("/usage?range=all");

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Could not load usage");
    expect(alert.textContent).toContain("upstream store timed out");
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.queryByText(/Failed to load/)).toBeNull();
  });

  // C8: the grid is a DataTable whose narrow widths drop whole priority
  // tiers, highest first, so it never runs past its column. Time and model
  // always show. The width is the table's measured width, mocked here.
  it("drops whole column tiers as the table narrows and keeps time and model", async () => {
    const headers = async (width: number) => {
      const measure = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
        width, height: 0, top: 0, left: 0, right: width, bottom: 0, x: 0, y: 0, toJSON: () => ({}),
      });
      stubGateway({ "/api/v1/admin/activity": { data: [RECORD] } });
      openConsole("/usage?range=all");
      await screen.findAllByTestId("usage-row");
      const names = screen.getAllByRole("columnheader").map((header) => header.textContent);
      measure.mockRestore();
      await resetGateway();
      return names;
    };

    expect(await headers(1440)).toHaveLength(12);
    expect(await headers(900)).toEqual(["Time", "Model", "Status", "Overhead", "Latency", "Cost"]);
    expect(await headers(390)).toEqual(["Time", "Model"]);
  });

  // C26: the ID filters type and show machine values in mono under a sans
  // placeholder, and the name filters stay sans. The key column holds one
  // line and cuts a long ID in the middle, so its head and tail both show.
  it("sets ID filters in mono under a sans placeholder and cuts a long key in the middle", async () => {
    const key = "key-fixture-long-id-for-the-middle-cut-0001";
    stubGateway({ "/api/v1/admin/activity": { data: [{ ...RECORD, key_id: key }] } });
    openConsole("/usage?range=all");

    const row = (await screen.findAllByTestId("usage-row"))[0];
    for (const name of ["Filter by key ID", "Filter by request ID"]) {
      const classes = screen.getByLabelText(name).className.split(/\s+/);
      expect(classes).toContain("font-mono");
      expect(classes).toContain("placeholder:font-sans");
    }
    for (const name of ["Filter by model", "Filter by provider"]) {
      expect(screen.getByLabelText(name).className.split(/\s+/)).not.toContain("font-mono");
    }
    const cell = row?.querySelector(`[title="${key}"]`);
    expect(cell?.textContent).toBe(key);
    expect(cell?.firstElementChild?.className).toContain("truncate");
    expect(cell?.lastElementChild?.className).toContain("whitespace-pre");
  });
});
