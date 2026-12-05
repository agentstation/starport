// @vitest-environment jsdom
import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { openConsole, resetGateway, stubGateway } from "@/test/console";

// Explore lists every catalog model, and each chat action says whether it
// can get an answer. Anthropic serves Claude Fable 5 but holds no usable
// credential, and OpenAI serves GPT-X with one.
const MODELS = {
  data: [
    {
      id: "anthropic/claude-fable-5",
      name: "Claude Fable 5",
      offerings: [
        {
          provider: "anthropic",
          provider_name: "Anthropic",
          provider_model_id: "claude-fable-5",
          operations: ["chat-completions"],
        },
      ],
    },
    {
      id: "openai/gpt-x",
      name: "GPT-X",
      offerings: [
        {
          provider: "openai",
          provider_name: "OpenAI",
          provider_model_id: "gpt-x",
          operations: ["chat-completions"],
        },
      ],
    },
  ],
};

const STATUS = {
  providers: [
    { provider_id: "anthropic", operator_credential: { usable: false }, shared_credentials: 0 },
    { provider_id: "openai", operator_credential: { usable: true } },
  ],
};

function gateway(status: object = STATUS, models: object = MODELS) {
  stubGateway({
    "/api/v1/models": models,
    "/api/v1/admin/providers": status,
    "/api/v1/presets": { data: [] },
    "/api/v1/providers": { providers: [] },
  });
}

afterEach(resetGateway);

test("a model without a usable credential stays in Explore", async () => {
  gateway();
  openConsole("/models");

  expect(await screen.findByText("Claude Fable 5")).toBeTruthy();
  expect(screen.getByText("GPT-X")).toBeTruthy();
});

test("the model page says why chat on a model without a credential fails", async () => {
  gateway();
  openConsole("/models/anthropic%2Fclaude-fable-5");

  const note = await screen.findByTestId("chat-readiness");
  await waitFor(() => expect(note.getAttribute("data-state")).toBe("no_credential"));
  expect(note.textContent).toBe(
    "No provider that serves this model has a usable credential. A send fails until an operator adds one in Providers.",
  );
  // The page that holds the fix is a link, not a name the reader must find.
  const link = within(note).getByRole("link", { name: "Providers" });
  expect(link.getAttribute("href")).toBe("/providers");
});

// A first run holds a catalog and no usable credential. Opening chat on a
// model that fails on the first send leads nowhere; the page says that no
// provider can answer and leads to the one page that fixes it.
test("chat with no provider that can answer leads to Providers", async () => {
  gateway({
    providers: [
      { provider_id: "anthropic", operator_credential: { usable: false }, shared_credentials: 0 },
      // A usable credential for a provider that serves no catalog model
      // answers nothing either.
      { provider_id: "ollama", operator_credential: { usable: true } },
    ],
  });
  openConsole("/chat");

  const cta = await screen.findByRole("link", { name: "Open Providers" });
  expect(cta.getAttribute("href")).toBe("/providers");
  expect(screen.getByText(/No provider with a usable credential serves a chat model yet/)).toBeTruthy();
  expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
  expect(screen.queryByText("Starter prompts")).toBeNull();
});

test("chat keeps its composer when a provider can answer", async () => {
  gateway();
  openConsole("/chat");

  expect(await screen.findByRole("textbox", { name: "Message" })).toBeTruthy();
  await waitFor(() =>
    expect(screen.getByTestId("chat-readiness").getAttribute("data-state")).toBe("ready"),
  );
  expect(screen.queryByRole("link", { name: "Open Providers" })).toBeNull();
});

test("the chat composer names the provider that can answer", async () => {
  gateway();
  openConsole("/chat");

  const note = await screen.findByTestId("chat-readiness");
  await waitFor(() => expect(note.getAttribute("data-state")).toBe("ready"));
  expect(note.textContent).toBe("Ready: OpenAI can answer chat completions with a usable credential.");
});

test("chat says readiness is not known when the key cannot read credentials", async () => {
  gateway({});
  openConsole("/chat");

  const note = await screen.findByTestId("chat-readiness");
  await waitFor(() => expect(note.getAttribute("data-state")).toBe("unknown"));
  expect(note.textContent).toMatch(/readiness is not known/);
});

test("chat says it cannot send when the gateway serves no catalog models", async () => {
  gateway(STATUS, { data: [] });
  openConsole("/chat");

  const note = await screen.findByTestId("chat-readiness");
  await waitFor(() => expect(note.getAttribute("data-state")).toBe("unavailable"));
  expect(note.textContent).toMatch(/serves no catalog models yet, so chat cannot send/);
});

test("compare states readiness for each model", async () => {
  gateway();
  openConsole("/chat?model=anthropic%2Fclaude-fable-5&compare=true");

  await waitFor(() => expect(screen.getAllByTestId("chat-readiness").length).toBeGreaterThan(0));
  const notes = screen.getAllByTestId("chat-readiness");
  const fable = notes.find((note) => within(note).queryByText(/anthropic\/claude-fable-5/));
  expect(fable?.getAttribute("data-state")).toBe("no_credential");
});

// D6. A shared credential pays a provider with no environment credential, so
// chat keeps its composer and names the provider; a shared count the gateway
// could not read is not a missing credential, so chat does not claim that no
// provider can answer.
test("chat keeps its composer when only a shared credential pays", async () => {
  gateway({
    providers: [
      { provider_id: "anthropic", operator_credential: { usable: false }, shared_credentials: 1 },
      { provider_id: "openai", operator_credential: { usable: false }, shared_credentials: 0 },
    ],
  });
  openConsole("/chat?model=anthropic%2Fclaude-fable-5");

  expect(await screen.findByRole("textbox", { name: "Message" })).toBeTruthy();
  const note = await screen.findByTestId("chat-readiness");
  await waitFor(() => expect(note.getAttribute("data-state")).toBe("ready"));
  expect(note.textContent).toBe("Ready: Anthropic can answer chat completions with a usable credential.");
  expect(screen.queryByRole("link", { name: "Open Providers" })).toBeNull();
});

test("chat with an unread shared plane keeps its composer and says readiness is not known", async () => {
  gateway({
    providers: [
      { provider_id: "anthropic", operator_credential: { usable: false } },
      { provider_id: "openai", operator_credential: { usable: false } },
    ],
  });
  openConsole("/chat?model=anthropic%2Fclaude-fable-5");

  expect(await screen.findByRole("textbox", { name: "Message" })).toBeTruthy();
  const note = await screen.findByTestId("chat-readiness");
  await waitFor(() => expect(note.getAttribute("data-state")).toBe("unknown"));
  expect(note.textContent).toMatch(/could not read the shared credentials/);
  expect(screen.queryByRole("link", { name: "Open Providers" })).toBeNull();
});
