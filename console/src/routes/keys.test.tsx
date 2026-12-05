// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);
afterEach(cleanup);

const MODELS = {
  data: [
    { id: "openai/gpt-x", name: "GPT-X" },
    { id: "anthropic/claude-fable-5", name: "Claude Fable 5" },
    { id: "meta/llama-3.1-8b-instruct", name: "Llama" },
  ],
};

describe("key form", () => {
  // The allowed models field is the catalog picker, so an operator picks
  // an ID the gateway serves instead of typing one from memory.
  it("opens the catalog picker for allowed models from the create form", async () => {
    stubGateway({
      "/api/v1/admin/keys": { keys: [] },
      "/api/v1/models": MODELS,
      "/api/v1/admin/keys/": () => json({}),
    });
    openConsole("/keys");

    fireEvent.click(await screen.findByRole("button", { name: /New key/ }));
    const dialog = await screen.findByRole("dialog", { name: "New API key" });
    const picker = within(dialog).getByRole("combobox", { name: "Allowed models" });
    fireEvent.focus(picker);
    fireEvent.change(picker, { target: { value: "gpt" } });

    const list = await within(dialog).findByRole("listbox");
    const options = within(list).getAllByRole("option");
    expect(options.map((option) => option.textContent)).toEqual(["openai/gpt-x"]);

    fireEvent.click(within(options[0]!).getByRole("button"));
    expect(within(dialog).getByRole("button", { name: "Remove openai/gpt-x" })).toBeTruthy();
    // The pick clears the draft, which closes the list until the next keystroke.
    expect(picker.getAttribute("aria-expanded")).toBe("false");
    fireEvent.change(picker, { target: { value: "a" } });
    const remaining = within(within(dialog).getByRole("listbox"))
      .getAllByRole("option")
      .map((option) => option.textContent);
    expect(remaining).toEqual(["anthropic/claude-fable-5", "meta/llama-3.1-8b-instruct"]);
  });
});

describe("scope pills", () => {
  it("reads the admin scope as every scope and folds the rest past four into a count", async () => {
    const { ScopePills } = await import("./keys");
    render(
      <>
        <div data-testid="admin">
          <ScopePills scopes={["admin"]} />
        </div>
        <div data-testid="many">
          <ScopePills
            scopes={["chat:write", "embeddings:write", "images:write", "audio:write", "rerank:write", "models:read"]}
          />
        </div>
        <div data-testid="wildcard">
          <ScopePills scopes={["*"]} />
        </div>
        <div data-testid="few">
          <ScopePills scopes={["chat:write", "models:read"]} />
        </div>
      </>,
    );
    expect(screen.getByTestId("admin").textContent).toBe("all scopes");
    expect(screen.getByTestId("wildcard").textContent).toBe("all scopes");
    // Law 1: amber marks action, links, focus, and selection. A scope chip is
    // none of them, so the all-scopes chip carries no accent.
    const allScopes = screen.getByTestId("admin").firstElementChild?.className ?? "";
    expect(allScopes).not.toMatch(/accent/);
    const many = screen.getByTestId("many");
    expect(many.textContent).toBe("chat:writeembeddings:writeimages:writeaudio:write+2");
    expect(
      within(many).getByRole("button", { name: "2 more scopes: rerank:write, models:read" }),
    ).toBeTruthy();
    expect(screen.getByTestId("few").textContent).toBe("chat:writemodels:read");
  });

  // The count was a 20px chip that was also the button. The button is now a
  // 24px target, 44px below md, around the same 20px chip, and negative
  // margins hold the row at the chip's height.
  it("gives the folded count a 24px target, 44px below md", async () => {
    const { ScopePills } = await import("./keys");
    render(<ScopePills scopes={["a:read", "b:read", "c:read", "d:read", "e:read"]} />);
    const count = screen.getByRole("button", { name: "1 more scopes: e:read" });
    const classes = count.className.split(" ");
    for (const size of ["min-h-6", "min-w-6", "-my-0.5", "max-md:min-h-11", "max-md:min-w-11", "max-md:-my-3"]) {
      expect(classes, size).toContain(size);
    }
    const chip = count.firstElementChild as HTMLElement;
    expect(chip.className.split(" ")).toContain("h-5");
    expect(chip.textContent).toBe("+1");
  });
});

describe("new key dialog", () => {
  // The admin scope checkbox was a 13px box. Its label is the target now.
  it("makes the admin scope label a full-size target that sets the scope", async () => {
    stubGateway({ "/api/v1/admin/keys": { keys: [] }, "/api/v1/models": MODELS });
    openConsole("/keys");

    fireEvent.click(await screen.findByRole("button", { name: /New key/ }));
    const dialog = await screen.findByRole("dialog", { name: "New API key" });
    const admin = within(dialog).getByRole("checkbox", { name: /Admin scope/ });
    const label = admin.closest("label") as HTMLElement;
    expect(label.className.split(" ")).toEqual(expect.arrayContaining(["min-h-6", "max-md:min-h-11"]));
    fireEvent.click(within(label).getByText(/can manage keys/));
    expect((admin as HTMLInputElement).checked).toBe(true);
  });
});

describe("keys table on a phone", () => {
  // A phone holds about 358px of table. The name and the row actions always
  // show; status joins them first as the table widens.
  it("keeps the name and actions and drops the rest by priority", async () => {
    stubGateway({
      "/api/v1/admin/keys": {
        keys: [{ id: "sk-starport-0123456789abcdef", name: "ci", scopes: ["admin"] }],
      },
    });
    const phone = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
      width: 358, height: 0, top: 0, left: 0, right: 358, bottom: 0, x: 0, y: 0, toJSON: () => ({}),
    });
    openConsole("/keys");

    await screen.findByRole("button", { name: "Delete ci" });
    const headers = screen.getAllByRole("columnheader").map((header) => header.textContent);
    expect(headers).toContain("Name");
    for (const dropped of ["Key", "Account", "Scopes", "Limits", "Status", "Created"]) {
      expect(headers).not.toContain(dropped);
    }
    phone.mockRestore();
  });
});

describe("admin access", () => {
  const KEY = {
    id: "k-1",
    name: "ci",
    scopes: ["chat:write"],
    active: true,
    created_at: "2026-09-01T10:00:00Z",
  };

  // The gateway names the admin plane each credential holds. A writer gets
  // the create and row controls; an auditor reads the same keys without them.
  it.each([
    { access: "write", controls: true },
    { access: "read", controls: false },
  ])("draws the key controls only for a writer ($access)", async ({ access, controls }) => {
    stubGateway({
      "/api/v1/auth/access": { admin_access: access },
      "/api/v1/admin/keys": { keys: [KEY] },
      "/api/v1/models": MODELS,
    });
    openConsole("/keys");

    expect(await screen.findByText("ci")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /New key/ }) !== null).toBe(controls);
    expect(screen.queryByRole("button", { name: "Delete ci" }) !== null).toBe(controls);
  });
});

describe("keys read failure", () => {
  // A failed read is QueryError with a retry, not a sentence that reads
  // like an empty result.
  it("names the failed read and refetches on Try again", async () => {
    let up = false;
    stubGateway({
      "/api/v1/admin/keys": () =>
        up ? json({ keys: [] }) : json({ error: { message: "database is locked" } }, 500),
    });
    openConsole("/keys");

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Could not load keys");
    expect(alert.textContent).toContain("database is locked");
    expect(screen.queryByText(/Failed to load/)).toBeNull();

    up = true;
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });
});

describe("allowed models with no catalog", () => {
  // The picker once showed an empty list when the catalog read failed, so a
  // failed read looked like a catalog with no match. The failure shows below
  // the field, outside the listbox, and an ID still commits.
  it("says the catalog did not load, outside the listbox", async () => {
    stubGateway({
      "/api/v1/admin/keys": { keys: [] },
      "/api/v1/models": () => json({ error: { message: "catalog down" } }, 500),
    });
    openConsole("/keys");

    fireEvent.click(await screen.findByRole("button", { name: /New key/ }));
    const dialog = await screen.findByRole("dialog", { name: "New API key" });
    const text = await within(dialog).findByText("Could not load the model catalog", {}, { timeout: 10_000 });
    const failure = text.closest("[role='alert']") as HTMLElement;
    expect(failure.closest("[role='listbox']")).toBeNull();
    expect(within(failure).getByRole("button", { name: "Try again" })).toBeTruthy();
  }, 15_000);
});
