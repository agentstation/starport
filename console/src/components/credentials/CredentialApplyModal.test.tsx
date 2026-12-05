// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import type { CredentialField } from "@/lib/api";

import { CredentialApplyModal } from "./CredentialApplyModal";

// The validate routes check only that Starport holds the stored credential.
// They never send it to the provider, so the result text says what was
// checked and never says that the credential works or that the provider
// refused it.
const FIELDS: CredentialField[] = [{ id: "api_key", kind: "secret", required: true }];

afterEach(cleanup);

async function applyWith(validate: () => Promise<{ valid?: boolean }>): Promise<string> {
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <CredentialApplyModal
        title="Groq credential"
        fields={FIELDS}
        apply={async () => ({})}
        validate={validate}
        onClose={() => {}}
      />
    </QueryClientProvider>,
  );
  fireEvent.change(screen.getByLabelText(/^API key/), {
    target: { value: "placeholder-value" },
  });
  fireEvent.click(screen.getByText("Apply credential"));
  await waitFor(() => expect(screen.getByText(/^Applied/)).toBeTruthy());
  return screen.getByText(/^Applied/).textContent ?? "";
}

test("a passed check says Starport has the stored credential, not that it works", async () => {
  const text = await applyWith(async () => ({ valid: true }));
  expect(text).toContain("Starport has the stored credential");
  expect(text).toContain("does not send the credential to the provider");
  expect(text).not.toMatch(/works/);
});

test("a failed check names Starport, not a provider rejection", async () => {
  const text = await applyWith(async () => ({ valid: false }));
  expect(text).toContain("Starport did not confirm the stored credential");
  expect(text).not.toMatch(/reject/);
});

test("a check that could not run reports its error", async () => {
  const text = await applyWith(async () => {
    throw new Error("network down");
  });
  expect(text).toContain("Validation could not run: network down");
});

// Each credential field has a visible label in words, a required marker
// when the catalog requires it, and a placeholder that is an example (the
// catalog default) or nothing, never the field id.
test("each credential field has a visible label, not an id placeholder", () => {
  const client = new QueryClient();
  render(
    <QueryClientProvider client={client}>
      <CredentialApplyModal
        title="Groq credential"
        fields={[
          { id: "api_key", kind: "secret", required: true },
          {
            id: "base_url",
            kind: "config",
            default: "https://api.example.invalid",
            description: "Override the provider endpoint.",
          },
        ]}
        apply={async () => ({})}
        validate={async () => ({})}
        onClose={() => {}}
      />
    </QueryClientProvider>,
  );
  const inputs = Array.from(document.querySelectorAll<HTMLInputElement>("[role=dialog] input"));
  expect(inputs).toHaveLength(2);
  for (const input of inputs) {
    // The label that names the input, whether it wraps the input or points
    // at it, holds visible text.
    expect(input.labels?.[0]?.textContent?.trim()).toBeTruthy();
    expect(input.getAttribute("aria-label")).toBeNull();
    expect(input.placeholder).not.toMatch(/_/);
  }
  const key = screen.getByLabelText(/^API key/) as HTMLInputElement;
  expect(key.getAttribute("aria-required")).toBe("true");
  expect(key.placeholder).toBe("");
  const base = screen.getByLabelText(/^Base URL/) as HTMLInputElement;
  expect(base.placeholder).toBe("https://api.example.invalid");
  expect(screen.getByText("Override the provider endpoint.")).toBeTruthy();
  expect(document.body.textContent).not.toMatch(/api_key|base_url/);
});
