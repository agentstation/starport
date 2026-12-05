// @vitest-environment jsdom
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { BackLink } from "./BackLink";

afterEach(cleanup);

test("the way back names the list, links to it, and is a 44px target below md", async () => {
  const rootRoute = createRootRoute({ component: () => <BackLink to="/providers">Providers</BackLink> });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  render(<RouterProvider router={router} />);

  const link = await screen.findByRole("link", { name: "Providers" });
  expect(link.getAttribute("href")).toBe("/providers");
  expect(link.className).toContain("max-md:min-h-11");
  expect(link.querySelector("svg")?.getAttribute("aria-hidden")).toBe("true");
});
