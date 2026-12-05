// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

// CPL-F4. A new conversation opens on a model that can answer, and the picker
// lists only the models that answer a chat turn. The catalog below puts an
// embedding model first so that catalog order alone cannot pass, and it gives
// the usable credential to the provider of the second chat model so that the
// first chat model alone cannot pass either.
const MODELS = {
  data: [
    {
      id: "openai/text-embedding-3-small",
      name: "Embedding 3 small",
      offerings: [
        {
          provider: "openai",
          provider_model_id: "text-embedding-3-small",
          operations: ["embeddings"],
        },
      ],
    },
    {
      id: "cohere/rerank-v3.5",
      name: "Rerank 3.5",
      offerings: [
        { provider: "cohere", provider_model_id: "rerank-v3.5", operations: ["rerank"] },
      ],
    },
    {
      id: "anthropic/claude-fable-5",
      name: "Claude Fable 5",
      offerings: [
        {
          provider: "anthropic",
          provider_model_id: "claude-fable-5",
          operations: ["chat-completions"],
        },
      ],
    },
    {
      id: "openai/gpt-x",
      name: "GPT-X",
      offerings: [
        { provider: "openai", provider_model_id: "gpt-x", operations: ["chat-completions"] },
      ],
    },
  ],
};

const STATUS = {
  providers: [
    { provider_id: "anthropic", operator_credential: { usable: false } },
    { provider_id: "openai", operator_credential: { usable: true } },
  ],
};

const LAST_MODEL_KEY = "starport.lastModel";

// stubGateway installs the in-memory localStorage the route reads, so the
// remembered model is written after it and cleared with it.
beforeEach(() => {
  stubGateway({
    "/api/v1/models": MODELS,
    "/api/v1/admin/providers": STATUS,
    "/api/v1/presets": { data: [] },
    "/api/v1/providers": { providers: [] },
  });
});

afterEach(resetGateway);

async function modelButton() {
  return screen.findByRole("button", { name: "Choose model" });
}

test("a new conversation opens on the first chat model a credentialed provider serves", async () => {
  openConsole("/chat");
  const button = await modelButton();
  await waitFor(() => expect(button.textContent).toMatch(/gpt-x/));
  expect(button.textContent).not.toMatch(/embedding/i);
});

test("the model the reader chose last wins while it still routes chat", async () => {
  localStorage.setItem(LAST_MODEL_KEY, "anthropic/claude-fable-5");
  openConsole("/chat");
  const button = await modelButton();
  await waitFor(() => expect(button.textContent).toMatch(/claude-fable-5/));
  // The catalog answered and the rule left the choice alone. The picker
  // holds the remembered model as selected once the catalog is in.
  fireEvent.click(button);
  const listbox = await screen.findByRole("listbox");
  const selected = await within(listbox).findByRole("option", { selected: true });
  expect(selected.textContent).toContain("anthropic/claude-fable-5");
});

test("a remembered model that answers no chat turn is replaced", async () => {
  localStorage.setItem(LAST_MODEL_KEY, "openai/text-embedding-3-small");
  openConsole("/chat");
  const button = await modelButton();
  await waitFor(() => expect(button.textContent).toMatch(/gpt-x/));
});

test("the picker lists the models that answer a chat turn and no other", async () => {
  openConsole("/chat");
  const button = await modelButton();
  await waitFor(() => expect(button.textContent).toMatch(/gpt-x/));
  fireEvent.click(button);
  const listbox = await screen.findByRole("listbox");
  const options = await within(listbox).findAllByRole("option");
  const ids = options.map((option) => option.textContent ?? "");
  expect(ids.some((text) => text.includes("openai/gpt-x"))).toBe(true);
  expect(ids.some((text) => text.includes("anthropic/claude-fable-5"))).toBe(true);
  expect(ids.some((text) => text.includes("text-embedding"))).toBe(false);
  expect(ids.some((text) => text.includes("rerank"))).toBe(false);
});

// A page load moves no focus. The browser starts the reader at the top of
// the document, so the first Tab reaches the skip link and not the composer.
test("the chat page takes no focus on load and the skip link comes first", async () => {
  openConsole("/chat");
  const button = await modelButton();
  await waitFor(() => expect(button.textContent).toMatch(/gpt-x/));

  expect(document.activeElement).toBe(document.body);
  const focusable = [
    ...document.querySelectorAll<HTMLElement>("a[href], button, textarea, input, select, [tabindex]"),
  ].filter((element) => element.tabIndex >= 0 && !element.hasAttribute("disabled"));
  expect(focusable[0]?.textContent).toBe("Skip to content");
  expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Chat");
});

// A failed models read is stated on the page with a retry. The picker is
// closed, so a failure shown only inside it would read as a page with no
// models.
test("a failed models read shows the failed-read state above the composer", async () => {
  stubGateway({
    "/api/v1/models": () => json({ error: { message: "synthetic failure", type: "server_error" } }, 500),
    "/api/v1/admin/providers": STATUS,
  });
  openConsole("/chat");

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("Could not load models");
  expect(within(alert).getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(screen.getByRole("textbox")).toBeTruthy();
});

// A listbox holds only options and groups. The picker's failure row is not
// an option, so it sits beside the listbox, not inside it.
test("the open picker states a failed models read outside its listbox", async () => {
  stubGateway({
    "/api/v1/models": () => json({ error: { message: "synthetic failure", type: "server_error" } }, 500),
    "/api/v1/admin/providers": STATUS,
  });
  openConsole("/chat");

  await screen.findByRole("alert");
  fireEvent.click(await modelButton());
  const list = await screen.findByRole("listbox", { name: "Models" });
  const alerts = screen.getAllByRole("alert");
  expect(alerts.length).toBeGreaterThanOrEqual(2);
  for (const alert of alerts) {
    expect(alert.textContent).toContain("Could not load models");
    expect(list.contains(alert)).toBe(false);
  }
});

test("starting a new conversation puts focus in the composer", async () => {
  openConsole("/chat");
  await modelButton();
  fireEvent.click(await screen.findByRole("button", { name: /new chat/i }));
  await waitFor(() => expect(document.activeElement?.tagName).toBe("TEXTAREA"));
});

// The chat turn names its model's maker beside the model name. The maker's
// logo answer comes from the authors list, so a maker with no mark draws its
// initials with no request that the logo route would answer with 404.
test("an answer from a maker with no mark draws initials with no logo request", async () => {
  stubGateway({
    "/api/v1/models": {
      data: [
        ...MODELS.data,
        {
          id: "quiet-chat/model-q",
          name: "Model Q",
          authors: [{ id: "quiet-labs-chat", name: "Quiet Chat" }],
          offerings: [
            { provider: "openai", provider_model_id: "model-q", operations: ["chat-completions"] },
          ],
        },
      ],
    },
    "/api/v1/admin/providers": STATUS,
    "/api/v1/authors": { authors: [{ id: "quiet-labs-chat", name: "Quiet Chat", has_logo: false }] },
  });
  localStorage.setItem(
    "starport.chats",
    JSON.stringify([
      {
        id: "thread-q",
        title: "Question for Q",
        model: "quiet-chat/model-q",
        params: {},
        updatedAt: Date.now(),
        messages: [
          { role: "user", content: "Hello" },
          { role: "assistant", content: "Hi there.", model: "quiet-chat/model-q" },
        ],
      },
    ]),
  );
  openConsole("/chat");

  fireEvent.click(await screen.findByText("Question for Q"));

  await screen.findByText("Hi there.");
  const initials = await screen.findByTestId("entity-initials");
  expect(initials.textContent).toBe("QC");
  const logoReads = vi
    .mocked(fetch)
    .mock.calls.map(([input]) => new URL(String(input), "http://localhost").pathname)
    .filter((path) => path.startsWith("/api/v1/logos/"));
  expect(logoReads).toEqual([]);
});
