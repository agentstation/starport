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
  fireEvent.change(screen.getByLabelText("api_key"), {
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
