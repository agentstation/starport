// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, test, vi } from "vitest";

import type { ActivityRecord } from "@/lib/api";

import {
  activityStats,
  checkedEnvNames,
  circuitBreakdown,
  EnvironmentCredentialPanel,
  HealthPanel,
  OfferingsTable,
  operatorEnvNames,
  reachableSummary,
  policyFacts,
  PolicySummary,
} from "./ProviderDetail";

// Unit tests run outside a live router: Link renders as a plain anchor
// with the resolved path and search string — the contract the page
// depends on.
vi.mock("@tanstack/react-router", () => ({
  Link: ({
    to,
    params,
    search,
    children,
    ...rest
  }: {
    to: string;
    params?: Record<string, string>;
    search?: Record<string, string>;
    children?: ReactNode;
  } & Record<string, unknown>) => {
    const path = Object.entries(params ?? {}).reduce(
      (resolved, [key, value]) => resolved.replace(`$${key}`, value),
      to,
    );
    const query = new URLSearchParams(search ?? {}).toString();
    return (
      <a href={query ? `${path}?${query}` : path} {...rest}>
        {children}
      </a>
    );
  },
}));

afterEach(() => {
  cleanup();
});

// --- Data policy summary

test("maps declared policies and headquarters to labeled facts", () => {
  expect(
    policyFacts({
      id: "groq",
      headquarters: "United States",
      policies: {
        retains_data: false,
        trains_on_data: false,
        retention: "30 days",
        moderated: true,
      },
    }),
  ).toEqual([
    // Retention prose is the full answer: the boolean never renders beside it.
    { label: "Retention", value: "30 days" },
    { label: "Training", value: "Does not train on your data" },
    { label: "Moderation", value: "Moderated by the provider" },
    { label: "Headquarters", value: "United States" },
  ]);
});

test("falls back to the retention verdict and links policy documents", () => {
  expect(
    policyFacts({
      id: "groq",
      policies: {
        retains_data: true,
        privacy_policy_url: "https://example.invalid/privacy",
      },
    }),
  ).toEqual([
    { label: "Retention", value: "Retains API data" },
    {
      label: "Privacy policy",
      value: "https://example.invalid/privacy",
      href: "https://example.invalid/privacy",
    },
  ]);
});

test("renders nothing when no policy facts are declared", () => {
  const { container } = render(<PolicySummary entry={{ id: "groq" }} />);
  expect(container.innerHTML).toBe("");
});

test("renders each fact as a label · value row", () => {
  render(
    <PolicySummary
      entry={{
        id: "groq",
        policies: { retention: "30 days", trains_on_data: false },
      }}
    />,
  );

  const summary = screen.getByTestId("policy-summary");
  expect(summary.textContent).toContain("Retention");
  expect(summary.textContent).toContain("30 days");
  expect(summary.textContent).toContain("Does not train on your data");
});

// --- Environment credential panel
//
// The panel reports one plane: the credential this gateway read from its own
// process environment. It never links to the keys page, because a gateway API
// key is not a provider credential and sending an operator there to fix a
// provider is what taught them the two were the same thing. The credential
// they can apply sits on this screen, in the panel beside it.

// noKeysLink asserts the separation the whole screen exists to make. Any
// anchor into /keys from this panel is the regression.
function noKeysLink(container: HTMLElement): void {
  expect(container.querySelector('a[href^="/keys"]')).toBeNull();
}

test("derives operator env names from the provider id", () => {
  expect(operatorEnvNames("groq")).toEqual([
    "GROQ_API_KEY",
    "STARPORT_GROQ_API_KEY",
  ]);
  expect(operatorEnvNames("azure-openai")).toEqual([
    "AZURE_OPENAI_API_KEY",
    "STARPORT_AZURE_OPENAI_API_KEY",
  ]);
});

test("states a usable credential without a fix-it path", () => {
  const { container } = render(
    <EnvironmentCredentialPanel
      providerId="groq"
      credential={{ state: "ready", usable: true }}
    />,
  );

  // The sentence names the variables the value came from, so "set" is
  // never ambiguous about where.
  expect(screen.getByText("GROQ_API_KEY")).toBeDefined();
  expect(container.textContent).toContain("in the gateway environment");
  noKeysLink(container);
});

test("names the variables to set and sends nobody to the keys page", () => {
  const { container } = render(
    <EnvironmentCredentialPanel providerId="groq" credential={undefined} />,
  );

  expect(
    screen.getByText(
      "This gateway read no environment credential for this provider.",
    ),
  ).toBeDefined();
  expect(screen.getByText("GROQ_API_KEY")).toBeDefined();
  expect(screen.getByText("STARPORT_GROQ_API_KEY")).toBeDefined();
  expect(
    screen.getByText(/store a shared credential below/),
  ).toBeDefined();
  noKeysLink(container);
});

test("parses the server's checked-environment detail", () => {
  expect(
    checkedEnvNames("checked STARPORT_GOOGLE_AI_STUDIO_API_KEY, GEMINI_API_KEY"),
  ).toEqual(["STARPORT_GOOGLE_AI_STUDIO_API_KEY", "GEMINI_API_KEY"]);
  expect(checkedEnvNames("credential source environment is denied")).toEqual([]);
  expect(checkedEnvNames(undefined)).toEqual([]);
});

test("prefers the server's checked env names over the derived guess", () => {
  render(
    <EnvironmentCredentialPanel
      providerId="google-ai-studio"
      credential={{
        state: "not_configured",
        usable: false,
        reason: "credential_not_configured",
        detail: "checked STARPORT_GOOGLE_AI_STUDIO_API_KEY, GEMINI_API_KEY",
      }}
    />,
  );

  expect(screen.getByText("STARPORT_GOOGLE_AI_STUDIO_API_KEY")).toBeDefined();
  expect(screen.getByText("GEMINI_API_KEY")).toBeDefined();
  // The naive client-side derivation is replaced by the authoritative list.
  expect(screen.queryByText("GOOGLE_AI_STUDIO_API_KEY")).toBeNull();
});

test("shows a source failure detail beneath the state line", () => {
  render(
    <EnvironmentCredentialPanel
      providerId="google-vertex"
      credential={{
        state: "unavailable",
        usable: false,
        reason: "credential_source_unavailable",
        detail: "credential source environment is unavailable",
      }}
    />,
  );

  expect(screen.getByTestId("credential-detail").textContent).toBe(
    "credential source environment is unavailable",
  );
});

test("surfaces the failure reason for a broken credential", () => {
  const { container } = render(
    <EnvironmentCredentialPanel
      providerId="groq"
      credential={{ state: "invalid", usable: false, reason: "credential_rejected" }}
    />,
  );

  expect(
    screen.getByText(
      /The environment credential is invalid \(credential rejected\)\./,
    ),
  ).toBeDefined();
  noKeysLink(container);
});

// --- Health math

function record(overrides: Partial<ActivityRecord>): ActivityRecord {
  return { timestamp: "2026-08-22T00:00:00Z", status: "ok", ...overrides };
}

test("computes rolling request, error, latency, and routing stats", () => {
  const stats = activityStats([
    record({ latency_ms: 100, routing_ms: 1 }),
    record({ latency_ms: 200, routing_ms: 2 }),
    record({ latency_ms: 300, routing_ms: 3 }),
    record({ status: "error", latency_ms: 400, routing_ms: 4 }),
  ]);

  expect(stats.requests).toBe(4);
  expect(stats.errorRate).toBe(0.25);
  expect(stats.p50LatencyMs).toBe(200);
  expect(stats.p95LatencyMs).toBe(400);
  expect(stats.medianRoutingMs).toBe(2);
});

test("reports an empty window as zero without fake latencies", () => {
  const stats = activityStats([]);

  expect(stats.requests).toBe(0);
  expect(stats.errorRate).toBe(0);
  expect(stats.p50LatencyMs).toBeUndefined();
});

test("orders the circuit breakdown by admission severity", () => {
  expect(
    circuitBreakdown([
      { provider_model_id: "a", state: "open" },
      { provider_model_id: "b", state: "healthy" },
      { provider_model_id: "c", state: "healthy" },
      { provider_model_id: "d", state: "unavailable" },
    ]),
  ).toEqual([
    ["healthy", 2],
    ["open", 1],
    ["unavailable", 1],
  ]);
});

test("states when the last hour carried no requests", () => {
  render(
    <HealthPanel
      offerings={[{ provider_model_id: "a", state: "healthy" }]}
      records={[]}
    />,
  );

  expect(
    screen.getByText("No requests through this provider in the last hour."),
  ).toBeDefined();
});

// The panel leads with the verdict the page header shows, so a degraded
// provider never reads healthy in its own health panel.
test("leads the health panel with the header verdict", () => {
  render(
    <HealthPanel
      offerings={[
        { provider_model_id: "a", state: "healthy", routing: { state: "routable" } },
        {
          provider_model_id: "b",
          state: "healthy",
          routing: { state: "unroutable", reason: "operation_unsupported" },
        },
      ]}
      records={[]}
      health={{ state: "degraded", label: "degraded" }}
    />,
  );

  expect(screen.getByTestId("health-badge").textContent).toBe("degraded");
  expect(screen.getByTestId("circuit-breakdown").textContent).toContain("Circuits");
});

test("reads the circuits as Not checked when no credential exists", () => {
  render(
    <HealthPanel
      offerings={[
        { provider_model_id: "a", state: "healthy" },
        { provider_model_id: "b", state: "healthy" },
      ]}
      records={[]}
      checked={false}
    />,
  );

  const breakdown = screen.getByTestId("circuit-breakdown");
  expect(breakdown.textContent).toContain("Not checked");
  expect(breakdown.textContent).not.toContain("Healthy");
});

// The routing count is the planner's verdict, not a check: beside "Not
// checked" it must not claim the offerings were reached.
test("an unchecked provider counts routable offerings, never reachable ones", () => {
  render(
    <HealthPanel
      offerings={[
        { provider_model_id: "a", state: "healthy", routing: { state: "routable" } },
        { provider_model_id: "b", state: "healthy", routing: { state: "routable" } },
      ]}
      records={[]}
      checked={false}
    />,
  );

  const panel = screen.getByTestId("health-panel");
  expect(screen.getByTestId("reachable-summary").textContent).toBe(
    "2 of 2 offerings are routable.",
  );
  expect(panel.textContent).not.toMatch(/reachable/);
});

test("renders window stats when the provider served requests", () => {
  render(
    <HealthPanel
      offerings={[{ provider_model_id: "a", state: "healthy" }]}
      records={[record({ latency_ms: 120, routing_ms: 1 })]}
    />,
  );

  expect(screen.getByText("Requests (1h)")).toBeDefined();
  expect(screen.getByText("0.0%")).toBeDefined();
});

// --- Served models

test("links each offering into the provider-filtered models list", () => {
  render(
    <OfferingsTable
      providerId="groq"
      offerings={[
        { provider_model_id: "llama-3.3-70b", state: "healthy" },
        { provider_model_id: "whisper-large", state: "open", reason: "rate_limited" },
      ]}
    />,
  );

  expect(
    screen.getByText("llama-3.3-70b").closest("a")?.getAttribute("href"),
  ).toBe("/models?provider=groq&q=llama-3.3-70b");
  expect(screen.getByText("Rate limited")).toBeDefined();
  expect(screen.getByText("Open")).toBeDefined();
});

// No wire value reaches the table: circuits, routing verdicts, and reasons
// all read as words.
test("shows no wire value with an underscore in the offerings table", () => {
  render(
    <OfferingsTable
      providerId="groq"
      offerings={[
        { provider_model_id: "a", state: "half_open", reason: "provider_unreachable" },
        {
          provider_model_id: "b",
          state: "healthy",
          routing: { state: "unroutable", reason: "operation_unsupported" },
        },
      ]}
    />,
  );

  const table = screen.getByRole("table", { name: "Served models" });
  expect(table.textContent).not.toMatch(/_/);
  expect(screen.getByText("Half open")).toBeDefined();
  expect(screen.getByText("Provider unreachable")).toBeDefined();
});

// With no credential, no request tested a circuit, so no cell claims one.
test("reads every circuit as Not checked when no credential exists", () => {
  render(
    <OfferingsTable
      providerId="groq"
      checked={false}
      offerings={[
        { provider_model_id: "a", state: "healthy" },
        { provider_model_id: "b", state: "healthy" },
      ]}
    />,
  );

  expect(screen.getAllByText("Not checked")).toHaveLength(2);
  expect(screen.queryByText("Healthy")).toBeNull();
});

// --- Reachability: an offering the planner drops stays healthy, so circuit
// state alone cannot show it. These cover the case the signal exists for.

test("counts only offerings a planning generation has judged", () => {
  expect(
    reachableSummary([
      { provider_model_id: "a", routing: { state: "routable" } },
      { provider_model_id: "b", routing: { state: "unroutable", reason: "operation_unsupported" } },
      { provider_model_id: "c", routing: { state: "unknown" } },
      { provider_model_id: "d" },
    ]),
  ).toEqual({ routable: 1, unroutable: 1, known: 2 });
});

test("reports how many advertised offerings are unroutable", () => {
  render(
    <HealthPanel
      offerings={[
        { provider_model_id: "a", state: "healthy", routing: { state: "routable" } },
        {
          provider_model_id: "b",
          state: "healthy",
          routing: { state: "unroutable", reason: "operation_unsupported" },
        },
      ]}
      records={[]}
    />,
  );

  const summary = screen.getByTestId("reachable-summary");
  expect(summary.textContent).toContain("1 of 2");
  expect(summary.textContent).toContain("1 advertised but unroutable");
});

test("stays silent when no planning generation has judged the offerings", () => {
  render(
    <HealthPanel
      offerings={[{ provider_model_id: "a", state: "healthy" }]}
      records={[]}
    />,
  );

  expect(screen.queryByTestId("reachable-summary")).toBeNull();
});

test("names the filter that dropped an unroutable offering", () => {
  render(
    <OfferingsTable
      providerId="groq"
      offerings={[
        {
          provider_model_id: "llama-3.3-70b",
          state: "healthy",
          routing: { state: "unroutable", reason: "operation_unsupported" },
        },
      ]}
    />,
  );

  expect(screen.getByText("Unroutable")).toBeDefined();
  expect(
    screen.getByText("The offering serves no operation this gateway routes."),
  ).toBeDefined();
});

// measuredWidth makes every element measure as the given width, so the
// DataTable decides its columns as it would on a screen that wide.
function measuredWidth(width: number) {
  return vi
    .spyOn(HTMLElement.prototype, "getBoundingClientRect")
    .mockReturnValue(DOMRect.fromRect({ width, height: 600 }));
}

function headers(): string[] {
  return screen.getAllByRole("columnheader").map((cell) => cell.textContent?.trim() ?? "");
}

// tableWidth is the width the shown columns need: the header row's minimum.
function tableWidth(): number {
  const row = document.querySelector<HTMLElement>('[style*="--min-width"]');
  return Number.parseFloat(row?.style.getPropertyValue("--min-width") ?? "NaN");
}

// A 390px phone leaves the table 356px: the model and its circuit fit, and
// the routing verdict and the reason drop by priority instead of clipping.
test("a phone-width offerings table shows the model and its circuit", () => {
  const spy = measuredWidth(356);
  render(
    <OfferingsTable
      providerId="groq"
      offerings={[{ provider_model_id: "llama-3.3-70b", state: "healthy" }]}
    />,
  );
  expect(headers()).toEqual(["Model", "Circuit"]);
  expect(tableWidth()).toBeLessThanOrEqual(356);
  spy.mockRestore();
});
