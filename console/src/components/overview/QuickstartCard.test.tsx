// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { TooltipProvider } from "@/components/ui/tooltip";

import { QuickstartCard } from "./QuickstartCard";

afterEach(cleanup);

test("the curl snippet renders whole at once and colors its tokens when Shiki is ready", async () => {
  render(
    <TooltipProvider>
      <QuickstartCard />
    </TooltipProvider>,
  );

  const code = screen.getByTestId("snippet-curl");
  // Plain text first: the snippet never waits on the highlighter.
  expect(code.textContent).toContain(`curl ${location.origin}/v1/chat/completions`);
  expect(code.textContent).toContain("Authorization: Bearer $STARPORT_API_KEY");

  await waitFor(() => {
    expect(code.querySelectorAll('[data-testid="snippet-line"]').length).toBe(4);
  });
  // Tokens carry a light color and a dark color; the theme picks one.
  const token = code.querySelector('[data-testid="snippet-line"] > span') as HTMLElement;
  expect(token.style.getPropertyValue("--sdm-c")).toMatch(/^#/);
  expect(token.style.getPropertyValue("--shiki-dark")).toMatch(/^#/);
  // The text is unchanged by highlighting.
  expect(code.textContent).toContain("Authorization: Bearer $STARPORT_API_KEY");
});

// A snippet wider than the card scrolls inside its frame. The frame is a
// labeled region a keyboard reader can focus, and a fade on its right edge
// shows while more of the snippet is out of view.
test("a snippet wider than its frame shows a fade until the reader scrolls to the end", async () => {
  const widths = {
    scrollWidth: { configurable: true, get: () => 600 },
    clientWidth: { configurable: true, get: () => 300 },
  };
  const saved = {
    scrollWidth: Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollWidth"),
    clientWidth: Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientWidth"),
  };
  Object.defineProperties(HTMLElement.prototype, widths);
  try {
    render(
      <TooltipProvider>
        <QuickstartCard />
      </TooltipProvider>,
    );

    const frame = screen.getByRole("region", { name: "curl snippet" });
    expect(frame.tabIndex).toBe(0);
    expect(frame.contains(screen.getByTestId("snippet-curl"))).toBe(true);
    expect(screen.getByTestId("snippet-more").getAttribute("aria-hidden")).toBe("true");

    frame.scrollLeft = 300;
    frame.dispatchEvent(new Event("scroll"));
    await waitFor(() => expect(screen.queryByTestId("snippet-more")).toBeNull());
  } finally {
    for (const [key, descriptor] of Object.entries(saved)) {
      if (descriptor) Object.defineProperty(HTMLElement.prototype, key, descriptor);
      else delete (HTMLElement.prototype as unknown as Record<string, unknown>)[key];
    }
  }
});

test("a snippet that fits its frame shows no fade", () => {
  render(
    <TooltipProvider>
      <QuickstartCard />
    </TooltipProvider>,
  );
  expect(screen.getByRole("region", { name: "curl snippet" })).toBeTruthy();
  expect(screen.queryByTestId("snippet-more")).toBeNull();
});
