// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import { EntityLogo, entityInitials } from "./EntityLogo";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function stubFetch(response: { ok: boolean; body?: string }) {
  const mock = vi.fn(() =>
    Promise.resolve({
      ok: response.ok,
      text: () => Promise.resolve(response.body ?? ""),
    }),
  );
  vi.stubGlobal("fetch", mock);
  return mock;
}

test("renders the bundled SVG inline when the gateway serves one", async () => {
  const mock = stubFetch({
    ok: true,
    body: '<svg fill="currentColor" viewBox="0 0 24 24"><path d="M0 0h24v24H0z"/></svg>',
  });
  render(<EntityLogo kind="providers" id="openai" name="OpenAI" />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-mark").querySelector("svg")).not.toBeNull();
  });
  expect(mock).toHaveBeenCalledWith("/api/v1/logos/providers/openai.svg");
});

test("tints monochrome marks through the theme text color", async () => {
  stubFetch({
    ok: true,
    body: '<svg fill="currentColor" viewBox="0 0 24 24"><path d="M0 0h24z"/></svg>',
  });
  render(<EntityLogo kind="providers" id="groq" name="Groq" />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-mark").querySelector("svg")).not.toBeNull();
  });
  // The wrapper carries the theme text color; the inlined currentColor
  // mark inherits it. An <img> tag could not do this.
  expect(screen.getByTestId("entity-mark").className).toContain("text-text-1");
});

test("tints a mark that names no fill at all", async () => {
  // The catalog can carry a bare glyph (models.dev ships raw
  // simple-icons paths); without a tint it renders the SVG default —
  // ink-black in every theme.
  stubFetch({
    ok: true,
    body: '<svg viewBox="0 0 24 24"><path d="M0 0h24v24H0z"/></svg>',
  });
  render(<EntityLogo kind="providers" id="hetzner" name="Hetzner" />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-mark").querySelector("svg")).not.toBeNull();
  });
  expect(screen.getByTestId("entity-mark").className).toContain("fill-current");
});

test("leaves a declared fill alone", async () => {
  stubFetch({
    ok: true,
    body: '<svg viewBox="0 0 24 24"><path fill="#D50C2D" d="M0 0h24v24H0z"/></svg>',
  });
  render(<EntityLogo kind="providers" id="fireworks-ai" name="Fireworks" />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-mark").querySelector("svg")).not.toBeNull();
  });
  expect(screen.getByTestId("entity-mark").className).not.toContain(
    "fill-current",
  );
});

test("falls back to two-letter initials when no mark is bundled", async () => {
  stubFetch({ ok: false });
  render(<EntityLogo kind="authors" id="bria" name="Bria AI" />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-initials").textContent).toBe("BA");
  });
});

test("falls back to initials when the fetch itself fails", async () => {
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))));
  render(<EntityLogo kind="authors" id="reka" name="Reka" />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-initials").textContent).toBe("RE");
  });
});

test("draws initials with no request when the catalog says no mark exists", () => {
  const mock = stubFetch({ ok: false });
  render(<EntityLogo kind="authors" id="no-mark-author" name="Quiet Labs" hasMark={false} />);

  // Initials on the first frame: no loading frame, and no request the logo
  // route would answer with 404.
  expect(screen.getByTestId("entity-initials").textContent).toBe("QL");
  expect(mock).not.toHaveBeenCalled();
});

test("asks the logo route when the catalog says a mark exists", async () => {
  const mock = stubFetch({ ok: true, body: "<svg viewBox='0 0 24 24' fill='red'/>" });
  render(<EntityLogo kind="authors" id="marked-author" name="Marked" hasMark />);

  await waitFor(() => {
    expect(screen.getByTestId("entity-mark")).toBeDefined();
  });
  expect(mock).toHaveBeenCalledWith("/api/v1/logos/authors/marked-author.svg");
});

// A caller that is still reading whether a mark exists holds the frame
// empty: no request yet, and no initials that a mark would then replace.
test("holds an empty frame with no request while the caller's mark answer is pending", async () => {
  const mock = stubFetch({ ok: true, body: "<svg viewBox='0 0 24 24' fill='red'/>" });
  const { rerender } = render(
    <EntityLogo kind="authors" id="deferred-author" name="Deferred Labs" deferred />,
  );

  expect(screen.getByTestId("entity-mark").innerHTML).toBe("");
  expect(screen.queryByTestId("entity-initials")).toBeNull();
  expect(mock).not.toHaveBeenCalled();

  rerender(<EntityLogo kind="authors" id="deferred-author" name="Deferred Labs" hasMark />);
  await waitFor(() =>
    expect(screen.getByTestId("entity-mark").querySelector("svg")).not.toBeNull(),
  );
  expect(mock).toHaveBeenCalledWith("/api/v1/logos/authors/deferred-author.svg");
});

test("fetches each mark once across many cards", async () => {
  const mock = stubFetch({ ok: true, body: "<svg viewBox='0 0 24 24'/>" });
  render(
    <>
      <EntityLogo kind="providers" id="mistral" name="Mistral" />
      <EntityLogo kind="providers" id="mistral" name="Mistral" />
    </>,
  );

  await waitFor(() => {
    expect(screen.getAllByTestId("entity-mark")).toHaveLength(2);
  });
  expect(mock).toHaveBeenCalledTimes(1);
});

test("derives initials from word boundaries", () => {
  expect(entityInitials("Black Forest Labs")).toBe("BF");
  expect(entityInitials("moonshot-ai")).toBe("MA");
  expect(entityInitials("Groq")).toBe("GR");
  expect(entityInitials("  ")).toBe("?");
});

test("the mono style paints a full-color mark through a currentColor mask", async () => {
  stubFetch({
    ok: true,
    body: '<svg viewBox="0 0 24 24"><path fill="#ff0000" d="M0 0h24v24H0z"/></svg>',
  });
  // This jsdom has no localStorage; the saved logo style reads "mono".
  vi.stubGlobal("localStorage", { getItem: () => "mono", setItem: () => undefined });
  render(<EntityLogo kind="providers" id="brand" name="Brand" />);

  const mask = await screen.findByTestId("entity-mask");
  // The brand fill never reaches the page: the SVG is a mask over the
  // theme ink, so no filter has to hard-code black or white.
  expect(screen.getByTestId("entity-mark").querySelector("svg")).toBeNull();
  expect(mask.style.getPropertyValue("--logo-mask")).toContain("data:image/svg+xml");
  expect(mask.className).toContain("mask-(--logo-mask)");
  expect(mask.className).toContain("bg-current");
});
