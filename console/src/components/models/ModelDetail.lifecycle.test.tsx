// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, test, vi } from "vitest";

import type { Model, ProviderRuntimeStatus } from "@/lib/api";

import { credentialSourcePill } from "@/components/credentials/SourcePill";
import { credentialExists } from "@/lib/providerCredential";

import { OfferingTable } from "./ModelDetail";

// A model offering carries four unlike facts, and a reader acts on each one
// differently. The catalog says where the offering stands in its life and
// whether the provider still publishes it. The credential says whether this
// deployment can pay for it at all. The catalog generation says where the
// facts came from. The router says whether it plans a route to it now. One
// cell that mixed two of these would send a reader to the wrong repair.

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { to: string; params?: unknown; children?: ReactNode }) => (
    <a href="#">{children}</a>
  ),
}));

afterEach(cleanup);

const model: Model = {
  id: "openai/gpt-x",
  offerings: [
    {
      provider: "openai",
      provider_model_id: "gpt-x",
      lifecycle: "deprecated",
      availability: "available",
    },
  ],
};

const providers: ProviderRuntimeStatus[] = [
  {
    provider_id: "openai",
    operator_credential: { state: "missing", usable: false },
    offerings: [
      {
        provider_model_id: "gpt-x",
        state: "open",
        routing: { state: "excluded", reason: "circuit_open" },
      },
    ],
  },
];

test("lifecycle, availability, credential, circuit, and routing are five elements", () => {
  render(<OfferingTable model={model} providers={providers} generation="01J9ABCDEFGHJKMNPQRS" />);

  // Each fact reads as words, never as the wire value (DESIGN.md).
  expect(screen.getByTestId("offering-lifecycle").textContent).toBe("Deprecated");
  expect(screen.getByTestId("offering-availability").textContent).toBe("Available");
  expect(screen.getByTestId("offering-credential").textContent).toBe("Missing");
  expect(screen.getByTestId("offering-circuit").textContent).toBe("Open");
  expect(screen.getByTestId("offering-routing").textContent).toBe("Excluded");
});

test("the model detail names the provenance of the offering facts", () => {
  render(<OfferingTable model={model} providers={providers} generation="01J9ABCDEFGHJKMNPQRS" />);

  expect(screen.getByTestId("offering-provenance").textContent).toBe(
    "These offerings come from catalog generation 01J9ABCDEFGHJKMNPQRS.",
  );
});

test("an unreported generation says so rather than leaving the provenance blank", () => {
  render(<OfferingTable model={model} providers={providers} />);

  expect(screen.getByTestId("offering-provenance").textContent).toBe(
    "The catalog generation behind these offerings is not reported.",
  );
});

test("availability never borrows the circuit cell when no runtime state exists", () => {
  render(<OfferingTable model={model} providers={[]} />);

  // No credential means no request went out, so the circuit was never
  // checked; and an unchecked circuit is not an availability.
  expect(screen.getByTestId("offering-circuit").textContent).toBe("Not checked");
  expect(screen.getByTestId("offering-availability").textContent).toBe("Available");
  expect(screen.getByTestId("offering-credential").textContent).toBe("Not set");
  expect(screen.getByTestId("offering-routing").textContent).toBe("Not planned");
});

test("a provider with no credential shows Not checked even when its circuit reads healthy", () => {
  // The runtime starts every circuit healthy. Without a credential no request
  // has tested it, so Healthy would claim a check that never ran.
  const unconfigured: ProviderRuntimeStatus[] = [
    {
      provider_id: "openai",
      operator_credential: { state: "not_configured", usable: false },
      shared_credentials: 0,
      offerings: [{ provider_model_id: "gpt-x", state: "healthy" }],
    },
  ];
  render(<OfferingTable model={model} providers={unconfigured} />);

  expect(screen.getByTestId("offering-circuit").textContent).toBe("Not checked");
  expect(screen.getByTestId("offering-credential").textContent).toBe("Not set");
});

test("no offering cell shows a wire value with an underscore", () => {
  const wire: ProviderRuntimeStatus[] = [
    {
      provider_id: "openai",
      operator_credential: { state: "not_configured", usable: false },
      offerings: [
        {
          provider_model_id: "gpt-x",
          state: "half_open",
          routing: { state: "catalog_retired" },
        },
      ],
    },
  ];
  const retired: Model = {
    ...model,
    offerings: [{ ...model.offerings![0]!, lifecycle: "catalog_retired", availability: "not_published" }],
  };
  const { container } = render(<OfferingTable model={retired} providers={wire} />);

  for (const cell of container.querySelectorAll('[role="cell"]')) {
    expect(cell.textContent ?? "").not.toMatch(/_/);
  }
});

test("availability is credential-specific", () => {
  expect(credentialSourcePill(undefined, false).label).toBe("Not set");
  expect(credentialSourcePill("missing", false).label).toBe("Missing");
  expect(credentialSourcePill("configured", true).label).toBe("Active");
  expect(credentialSourcePill("denied", false).label).toBe("Denied");
  expect(credentialExists(undefined)).toBe(false);
  expect(credentialExists({ state: "not_configured", usable: false })).toBe(false);
  expect(credentialExists({ state: "denied", usable: false })).toBe(true);
  expect(credentialExists({ state: "ready", usable: true })).toBe(true);
});

// D6. The credential cell and the circuit read one rule: a shared credential
// pays a provider with no environment credential, and a shared count the
// gateway could not read is Unknown, never Not set.
test("the offering credential names each posture and the circuit follows it", () => {
  const posture = (status: Partial<ProviderRuntimeStatus>): ProviderRuntimeStatus[] => [
    {
      provider_id: "openai",
      operator_credential: { state: "not_configured", usable: false },
      offerings: [{ provider_model_id: "gpt-x", state: "healthy" }],
      ...status,
    },
  ];
  const cases: Array<[Partial<ProviderRuntimeStatus>, string, string]> = [
    [{ shared_credentials: 1 }, "Shared", "Healthy"],
    [{ operator_credential: { state: "ready", usable: true }, shared_credentials: 0 }, "Active", "Healthy"],
    [{ shared_credentials: 0 }, "Not set", "Not checked"],
    [{}, "Unknown", "Healthy"],
  ];
  for (const [status, credential, circuit] of cases) {
    const view = render(<OfferingTable model={model} providers={posture(status)} />);
    const cell = screen.getByTestId("offering-credential");
    expect(cell.textContent).toBe(credential);
    expect(screen.getByTestId("offering-circuit").textContent).toBe(circuit);
    if (credential === "Shared") {
      expect(within(cell).getByText("Shared").getAttribute("title")).toMatch(/Account grants decide/);
    }
    if (credential === "Unknown") {
      expect(within(cell).getByText("Unknown").getAttribute("title")).toMatch(
        /could not read the shared credentials/,
      );
    }
    view.unmount();
  }
});
