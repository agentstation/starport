// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import { TooltipProvider } from "@/components/ui/tooltip";

import { EndpointsCard } from "./EndpointsCard";

afterEach(cleanup);

test("each endpoint label is the copy control of its row, stated once", async () => {
  const writeText = vi.fn(async () => {});
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  render(
    <TooltipProvider>
      <EndpointsCard />
    </TooltipProvider>,
  );

  const buttons = screen.getAllByRole("button");
  expect(buttons.map((button) => button.getAttribute("aria-label"))).toEqual([
    "Copy OpenAI SDK",
    "Copy OpenRouter SDK",
    "Copy Health",
  ]);
  // The name appears once per row: on the button, not beside it too.
  expect(screen.getAllByText("OpenAI SDK")).toHaveLength(1);

  fireEvent.click(buttons[0]!);
  expect(writeText).toHaveBeenCalledWith(`${location.origin}/v1`);
  expect(await screen.findByText("Copied")).toBeTruthy();
});

// Every endpoint shares the origin, so a narrow card that truncates the whole
// URL from the end shows three identical rows. The path renders apart from the
// origin and never shrinks; the origin is the part that truncates.
test("the path of each endpoint stays whole when the origin truncates", () => {
  render(
    <TooltipProvider>
      <EndpointsCard />
    </TooltipProvider>,
  );

  const path = screen.getByText("/api/v1");
  expect(path.className).toContain("shrink-0");
  expect(path.className).not.toContain("truncate");
  const code = path.closest("code");
  expect(code?.getAttribute("title")).toBe(`${location.origin}/api/v1`);
  expect(code?.textContent).toBe(`${location.origin}/api/v1`);
  expect(code?.firstElementChild?.className).toContain("truncate");
});
