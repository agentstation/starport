// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, test, vi } from "vitest";

import type { ProviderRuntimeStatus } from "@/lib/api";

import { credentialBlocked, ProvidersCard } from "./ProvidersCard";

// The card reads the provider status and the catalog. Each test sets the
// providers the stub answers with; the catalog lists one model for each of
// groq, anthropic, and openai, and none for ollama.
const gateway = vi.hoisted(() => ({
  providers: [] as unknown[],
  models: [
    { id: "meta/llama-3.1-8b", offerings: [{ provider: "groq", provider_model_id: "llama-3.1-8b" }] },
    { id: "meta/llama-3.3-70b", offerings: [{ provider: "groq", provider_model_id: "llama-3.3-70b" }] },
    { id: "anthropic/claude-fable-5", offerings: [{ provider: "anthropic", provider_model_id: "claude-fable-5" }] },
    { id: "openai/gpt-x", offerings: [{ provider: "openai", provider_model_id: "gpt-x" }] },
  ] as unknown[],
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    providerStatus: async () => ({
      revision: 1,
      catalog_generation_id: "gen-0123456789abcdef",
      providers: gateway.providers,
    }),
    listModels: async () => gateway.models,
  };
});

// The card links each blocked provider to its page. Outside a live
// router, Link renders as a plain anchor whose href is the resolved path.
vi.mock("@tanstack/react-router", () => ({
  Link: ({
    to,
    params,
    children,
    ...rest
  }: {
    to: string;
    params?: Record<string, string>;
    children?: ReactNode;
  } & Record<string, unknown>) => {
    const href = Object.entries(params ?? {}).reduce(
      (path, [key, value]) => path.replace(`$${key}`, value),
      to,
    );
    return (
      <a href={href} {...rest}>
        {children}
      </a>
    );
  },
}));

afterEach(cleanup);

function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  render(
    <QueryClientProvider client={client}>
      <ProvidersCard />
    </QueryClientProvider>,
  );
}

const usable: ProviderRuntimeStatus = {
  provider_id: "groq",
  adapter: { state: "ready" },
  operator_credential: { state: "ready", usable: true },
};

const invalid: ProviderRuntimeStatus = {
  provider_id: "anthropic",
  adapter: { state: "ready" },
  operator_credential: {
    state: "invalid",
    reason: "authentication_failed",
    usable: false,
  },
  shared_credentials: 0,
};

const unconfigured: ProviderRuntimeStatus = {
  provider_id: "openai",
  adapter: { state: "ready" },
  operator_credential: { state: "not_configured", usable: false },
  shared_credentials: 0,
};

test("a credentialed provider the gateway cannot use is named with its reason", async () => {
  gateway.providers = [usable, invalid, unconfigured];
  mount();

  const list = await screen.findByTestId("credential-reasons");
  const rows = within(list).getAllByRole("listitem");
  expect(rows.map((row) => row.textContent)).toEqual([
    "anthropicauthentication failed",
  ]);
  // The row links to the provider page, where the fix lives.
  expect(within(list).getByRole("link").getAttribute("href")).toBe(
    "/providers/anthropic",
  );
  // The counts still read as before: three known, two credentialed, one usable.
  expect(screen.getByText("Known").nextElementSibling?.textContent).toBe("3");
  expect(screen.getByText("Credentialed").nextElementSibling?.textContent).toBe("2");
  expect(screen.getByText("Usable").nextElementSibling?.textContent).toBe("1");
});

test("each count opens the providers it counts, and each name links to its page", async () => {
  gateway.providers = [usable, invalid, unconfigured];
  mount();

  fireEvent.click(await screen.findByTestId("count-credentialed"));
  const list = await screen.findByTestId("count-credentialed-list");
  const links = within(list).getAllByRole("link");
  expect(links.map((link) => link.textContent)).toEqual(["anthropic", "groq"]);
  expect(links.map((link) => link.getAttribute("href"))).toEqual([
    "/providers/anthropic",
    "/providers/groq",
  ]);
});

test("a count of zero explains itself instead of opening an empty list", async () => {
  gateway.providers = [unconfigured];
  mount();

  fireEvent.click(await screen.findByTestId("count-usable"));
  expect(
    await screen.findByText("No provider holds a usable credential for a catalog model."),
  ).toBeTruthy();
  expect(screen.queryByTestId("count-usable-list")).toBeNull();
});

test("the reason list stays absent when every credential is usable", async () => {
  gateway.providers = [usable, unconfigured];
  mount();

  await screen.findByText("Known");
  expect(screen.queryByTestId("credential-reasons")).toBeNull();
});

test("credentialBlocked falls back to the state when the reason is absent", () => {
  expect(
    credentialBlocked([
      { provider_id: "b", operator_credential: { state: "refreshing", usable: false }, shared_credentials: 0 },
      {
        provider_id: "a",
        operator_credential: { state: "denied", reason: "credential_source_denied", usable: false },
        shared_credentials: 0,
      },
      unconfigured,
      usable,
    ]),
  ).toEqual([
    { providerId: "a", reason: "credential source denied" },
    { providerId: "b", reason: "refreshing" },
  ]);
});

const ollama: ProviderRuntimeStatus = {
  provider_id: "ollama",
  adapter: { state: "no_offerings" },
  operator_credential: { state: "ready", usable: true },
};

// A first run often holds one usable credential: the local runtime that
// needs none. It serves no catalog model, so it answers nothing, and the
// card must not call it usable. The card counts what the usable providers
// actually route instead.
test("a usable credential for a provider with no catalog models is not usable", async () => {
  gateway.providers = [ollama, invalid, unconfigured];
  mount();

  const list = await screen.findByTestId("credential-reasons");
  expect(within(list).getAllByRole("listitem").map((row) => row.textContent)).toEqual([
    "anthropicauthentication failed",
    "ollamaserves no catalog models",
  ]);
  expect(screen.getByText("Credentialed").nextElementSibling?.textContent).toBe("2");
  expect(screen.getByText("Usable").nextElementSibling?.textContent).toBe("0");
  expect(screen.getByText("Routable models").nextElementSibling?.textContent).toBe("0");
});

test("routable models counts the catalog models a usable provider serves", async () => {
  gateway.providers = [usable, invalid, ollama];
  mount();

  const routable = await screen.findByTestId("count-routable");
  expect(routable.getAttribute("href")).toBe("/models");
  expect(screen.getByText("Routable models").nextElementSibling?.textContent).toBe("2");
  expect(screen.getByText("Usable").nextElementSibling?.textContent).toBe("1");
});

// D6. The counts read the one credential rule (lib/providerCredential): a
// shared credential makes a provider credentialed, usable, and routable, and
// a shared count the gateway could not read makes the counts unknown.
const sharedOnly: ProviderRuntimeStatus = {
  provider_id: "anthropic",
  adapter: { state: "ready" },
  operator_credential: { state: "not_configured", usable: false },
  shared_credentials: 2,
};

test("a shared-only provider counts as credentialed, usable, and routable", async () => {
  gateway.providers = [{ ...usable, shared_credentials: 0 }, sharedOnly, unconfigured];
  mount();

  await screen.findByText("Known");
  expect(screen.getByText("Credentialed").nextElementSibling?.textContent).toBe("2");
  expect(screen.getByText("Usable").nextElementSibling?.textContent).toBe("2");
  // groq serves two catalog models and anthropic one.
  expect(screen.getByText("Routable models").nextElementSibling?.textContent).toBe("3");
  expect(screen.queryByTestId("credential-reasons")).toBeNull();
  expect(credentialBlocked([sharedOnly, unconfigured])).toEqual([]);
});

test("an unread shared plane shows a dash, not a count, and names no provider as blocked", async () => {
  const unread: ProviderRuntimeStatus = {
    provider_id: "openai",
    adapter: { state: "ready" },
    operator_credential: { state: "not_configured", usable: false },
  };
  gateway.providers = [usable, unread];
  mount();

  await screen.findByText("Known");
  expect(screen.getByText("Known").nextElementSibling?.textContent).toBe("2");
  expect(screen.getByText("Credentialed").nextElementSibling?.textContent).toBe("—");
  expect(screen.getByText("Usable").nextElementSibling?.textContent).toBe("—");
  expect(screen.getByText("Routable models").nextElementSibling?.textContent).toBe("—");
  expect(screen.queryByTestId("credential-reasons")).toBeNull();

  fireEvent.click(screen.getByTestId("count-usable"));
  expect(
    await screen.findByText("The gateway could not read the shared credentials, so this count is not known."),
  ).toBeTruthy();
  expect(screen.queryByTestId("count-usable-list")).toBeNull();
});
