// @vitest-environment jsdom
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { LoadFailed } from "./LoadFailed";
import { QueryError } from "./QueryError";

// A failed read names what is missing, quotes the failure, and offers the
// action that can change the answer, so it never reads as an empty result.

afterEach(cleanup);

async function renderInRouter(node: ReactNode) {
  const rootRoute = createRootRoute({ component: () => <>{node}</> });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  render(<RouterProvider router={router} />);
  return screen.findByRole("alert");
}

describe("QueryError", () => {
  it.each(["framed", "inset", "inline"] as const)(
    "%s names the resource, quotes the failure, and retries through refetch",
    async (variant) => {
      const refetch = vi.fn();
      const alert = await renderInRouter(
        <QueryError variant={variant} what="models" error={new Error("gateway answered 503")} onRetry={refetch} />,
      );

      expect(alert.textContent).toContain("Could not load models");
      const message = screen.getByText("gateway answered 503");
      expect(message.getAttribute("class")).toContain("font-mono");

      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      expect(refetch).toHaveBeenCalledTimes(1);
    },
  );

  it("offers the fix link beside the retry", async () => {
    await renderInRouter(
      <QueryError what="provider credentials" error="unauthorized" fix={{ label: "Open settings", to: "/settings" }} />,
    );

    const link = screen.getByRole("link", { name: "Open settings" });
    expect(link.getAttribute("href")).toBe("/settings");
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("shows no message line and no actions when it has neither", async () => {
    const alert = await renderInRouter(<QueryError variant="inline" what="usage" error={{ status: 500 }} />);

    expect(alert.textContent).toBe("Could not load usage");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("keeps the LoadFailed name as the inline layout", async () => {
    const refetch = vi.fn();
    const alert = await renderInRouter(<LoadFailed what="sign-in options" error="offline" onRetry={refetch} />);

    expect(alert.getAttribute("data-slot")).toBe("query-error");
    expect(alert.textContent).toContain("Could not load sign-in options");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(refetch).toHaveBeenCalledTimes(1);
  });
});
