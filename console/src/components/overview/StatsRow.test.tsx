// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import type { SystemMetrics } from "@/lib/api";
import { GATEWAY_ADDED, GATEWAY_SERVICE } from "@/lib/timing";
import { resetGateway, stubGateway } from "@/test/console";

import { StatsRow } from "./StatsRow";

afterEach(resetGateway);

function overview(body: SystemMetrics) {
  stubGateway({ "/api/v1/admin/metrics": body });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { container } = render(
    <QueryClientProvider client={client}>
      <StatsRow />
    </QueryClientProvider>,
  );
  return container;
}

// A gateway with no traffic reports every percentile as 0. A 0ms latency
// reads as a measured, very fast gateway, and 24 flat buckets read as a
// measured quiet day. Neither was measured, so the card says so.
test("an empty window shows a dash for each timing and no trend", async () => {
  const container = overview({
    requests: { total: 0, errors: 0, rate_1min: 0 },
    latency: { p50: 0, p95: 0, p99: 0, boundary: GATEWAY_SERVICE, complete: false },
    overhead: { p50: 0, p95: 0, p99: 0, boundary: GATEWAY_ADDED, complete: false },
    sample: { records: 0, window: "24h0m0s", truncated: false },
  });

  expect(await screen.findByText("No requests in 24 hours")).toBeTruthy();
  expect(screen.queryByText(/0ms/)).toBeNull();
  expect(screen.getAllByText("—").length).toBeGreaterThanOrEqual(2);
  expect(screen.queryByText(/end to end/)).toBeNull();
  expect(container.querySelector("svg")).toBeNull();
});

test("a window with requests keeps its timings and trends", async () => {
  const container = overview({
    requests: { total: 12, errors: 0, rate_1min: 1 },
    latency: { p50: 420, p95: 900, p99: 1500, boundary: GATEWAY_SERVICE, complete: false },
    overhead: { p50: 3, p95: 8, p99: 12, boundary: GATEWAY_ADDED, complete: false },
    sample: { records: 12, window: "24h0m0s", truncated: false },
  });

  expect(await screen.findByText("420ms")).toBeTruthy();
  expect(screen.getByText("p95 900ms")).toBeTruthy();
  expect(screen.queryByText("No requests in 24 hours")).toBeNull();
  expect(container.querySelectorAll("svg").length).toBeGreaterThan(0);
});

// Requests that spent no tokens leave the token count at zero. The sample
// beside it may still hold records, and a line or a delta under the zero
// would claim a measured change that the headline denies.
test("a stat whose value is zero draws no trend and no delta", async () => {
  const container = overview({
    requests: { total: 12, errors: 0, rate_1min: 1 },
    tokens: { total: 0 },
    latency: { p50: 420, p95: 900, p99: 1500, boundary: GATEWAY_SERVICE, complete: false },
    overhead: { p50: 3, p95: 8, p99: 12, boundary: GATEWAY_ADDED, complete: false },
    sample: { records: 12, window: "24h0m0s", truncated: false },
  });

  expect(await screen.findByText("No tokens in 24 hours")).toBeTruthy();
  const tokens = screen.getByText("Tokens").parentElement;
  expect(tokens?.querySelector("svg")).toBeNull();
  expect(tokens?.textContent).not.toMatch(/%/);
  const errors = screen.getByText("Errors").parentElement;
  expect(errors?.querySelector("svg")).toBeNull();
  const requests = screen.getByText("Requests 24h").parentElement;
  expect(requests?.querySelector("svg")).not.toBeNull();
  expect(container.querySelectorAll("svg").length).toBe(1);
});
