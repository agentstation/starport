// @vitest-environment jsdom
import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import { NAV_SECTIONS } from "@/components/shell/Shell";
import { READ_TIMEOUT_MS } from "@/lib/api";
import { json, openConsole, resetGateway, stubGateway } from "@/test/console";

// The one model the stubbed gateway knows. Its id holds a slash, which is
// the shape every catalog id has and the shape a path segment cannot hold
// unencoded.
const MODEL = {
  id: "anthropic/claude-sonnet-5",
  name: "Claude Sonnet 5",
  context_length: 200_000,
  authors: [],
};

const answers = {
  "/api/v1/models": { data: [MODEL] },
  "/api/v1/admin/providers": { providers: [] },
};

beforeEach(() => stubGateway(answers));
// A test that faked the clock gets the real one back before the reset, which
// awaits a real request.
afterEach(async () => {
  vi.useRealTimers();
  await resetGateway();
});

// fakeClock moves setTimeout, setInterval, Date, and performance together, so
// the read bound, the router's pending threshold, and the query client read
// one clock however busy the machine is. realTimeout is taken before the
// clock is faked, so each turn lets real work, such as a fetch promise or a
// React commit, run while the fake clock does not move.
function fakeClock() {
  const realTimeout = setTimeout;
  vi.useFakeTimers({
    toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date", "performance"],
  });
  const turn = async () => {
    await vi.advanceTimersByTimeAsync(0);
    await new Promise((resolve) => realTimeout(resolve, 0));
  };
  return {
    turn,
    // advance moves the clock in 100 ms steps with a turn after each, so a
    // timer that one step's work sets fires in a later step.
    advance: async (ms: number) => {
      for (let moved = 0; moved < ms; moved += 100) {
        await vi.advanceTimersByTimeAsync(Math.min(100, ms - moved));
        await turn();
      }
    },
  };
}

// An unencoded id typed into the address bar spans two segments and matches
// no route. The page names the list the reader wanted and links to it,
// rather than the router's bare default.
test("an address the router cannot match names the missing model and links to the list", async () => {
  openConsole("/models/unknown/unknown");

  expect(await screen.findByRole("heading", { name: "No model at this address" })).toBeTruthy();
  expect(screen.getByText("unknown/unknown")).toBeTruthy();
  const back = screen
    .getAllByRole("link", { name: "Models" })
    .find((link) => !link.closest("nav"));
  expect(back?.getAttribute("href")).toBe("/models");
});

// The detail route matches, and its loader learns from the catalog that the
// id names nothing. That is the same page, reached through notFound().
test("a model the catalog does not hold renders the not-found page", async () => {
  openConsole("/models/nope");

  expect(await screen.findByRole("heading", { name: "No model at this address" })).toBeTruthy();
  expect(screen.getByText("nope")).toBeTruthy();
});

// The sidebar matches by prefix, so a reader on a detail page still sees
// which list they are in. The overview matches exactly, or it would light
// up everywhere.
test("the models link stays active on a model detail route", async () => {
  openConsole("/models/anthropic%2Fclaude-sonnet-5");

  await screen.findByRole("heading", { name: "Claude Sonnet 5" });
  const nav = screen.getByRole("navigation", { name: "Console" });
  expect(within(nav).getByRole("link", { name: "Models" }).getAttribute("aria-current")).toBe(
    "page",
  );
  expect(within(nav).getByRole("link", { name: "Overview" }).getAttribute("aria-current")).toBeNull();
});

// The router encodes a param into one segment and decodes it on the way
// back, so an id with a slash survives a navigation, the address bar, and
// the route that reads it.
test("a model id with a slash round-trips through the address as one segment", async () => {
  const router = openConsole("/models");
  await screen.findByRole("navigation", { name: "Console" });

  await router.navigate({ to: "/models/$modelId", params: { modelId: MODEL.id } });

  await waitFor(() =>
    expect(router.state.location.pathname).toBe("/models/anthropic%2Fclaude-sonnet-5"),
  );
  expect(await screen.findByRole("heading", { name: "Claude Sonnet 5" })).toBeTruthy();
  // The header ID is cut in the middle; its title holds the whole ID.
  expect(screen.getByTitle("anthropic/claude-sonnet-5")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Copy model ID" })).toBeTruthy();
});

// hangGateway answers no read. Each fetch stays open until its signal aborts,
// the way a browser fetch does, so the console's own read bound decides when
// a read ends. It records each read as its path and query.
function hangGateway() {
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), "http://localhost");
      calls.push(url.pathname + url.search);
      return new Promise<Response>((_, reject) => {
        init?.signal?.addEventListener("abort", () =>
          reject(init.signal?.reason ?? new DOMException("aborted", "AbortError")),
        );
      });
    }),
  );
  return calls;
}

const PAGES: ReadonlyArray<[string, string]> = NAV_SECTIONS.flatMap((section) =>
  section.items.filter((item) => !item.fullPage).map((item) => [item.to, item.label] as [string, string]),
);

// A gateway that never answers must not hold the console blank. The shell
// and the page title paint at once, and the page area shows the skeleton of
// that page while its reads wait. The clock is fake, so 500 ms is the
// console's own time and not the test machine's.
test.each(PAGES)("with every read hung, %s paints the shell and its own header within 500 ms", async (path, title) => {
  hangGateway();
  const clock = fakeClock();
  openConsole(path);
  await clock.advance(500);

  expect(screen.getByRole("navigation", { name: "Console" })).toBeTruthy();
  const heading = screen.getByRole("heading", { level: 1 });
  if (path === "/") expect(heading.textContent).toBe("Status: Connecting");
  else expect(heading.textContent).toBe(title);
  expect(screen.getAllByRole("status").length).toBeGreaterThan(0);
});

test("with every read hung, a detail route paints the shell and its way back within 500 ms", async () => {
  hangGateway();
  const clock = fakeClock();
  openConsole("/models/anthropic%2Fclaude-sonnet-5");
  await clock.advance(500);

  const nav = screen.getByRole("navigation", { name: "Console" });
  const back = screen.getAllByRole("link", { name: "Models" });
  expect(back.some((link) => !nav.contains(link))).toBe(true);
  expect(screen.getAllByRole("status").length).toBeGreaterThan(0);
});

// ROUTES is every page the sidebar opens in the shell, and one detail route
// of each kind.
const ROUTES: ReadonlyArray<string> = [
  ...PAGES.map(([path]) => path),
  "/models/anthropic%2Fclaude-sonnet-5",
  "/providers/openai",
  "/authors/anthropic",
];

function couldNotLoad(): boolean {
  return screen.queryAllByRole("alert").some((alert) => /Could not load/.test(alert.textContent ?? ""));
}

// A gateway that never answers costs a reader one read bound, not two. The
// access gate, a route loader, and the page all start their reads when the
// address opens, so the first failure shows once the bound passes. A read
// that a hold cancelled or started late would run a second bound, and it
// shows here as a path read twice or as no failure by 20 seconds.
test.each(ROUTES)("with every read hung, %s shows a failure within 20 seconds", async (path) => {
  const calls = hangGateway();
  const clock = fakeClock();
  openConsole(path);
  await clock.advance(20_000);

  expect(couldNotLoad()).toBe(true);
  const repeated = calls.filter((read, index) => calls.indexOf(read) !== index);
  expect(repeated).toEqual([]);
});

// A page's reads start when its address opens. A route loader that awaits
// the page's main read mounts the page only after that read ends, so a read
// the page starts itself would start one full bound late, and its failure
// would show after two bounds. Every path a page reads by the end of two
// bounds was already in flight before the first bound ended. A logo is not
// such a read: it has no failure to show, and the page draws the name's
// mark in its place.
const readPath = (read: string) => read.split("?")[0] ?? read;
test.each(ROUTES)("with every read hung, %s starts each of its reads within the first bound", async (path) => {
  const calls = hangGateway();
  const clock = fakeClock();
  openConsole(path);
  await clock.advance(READ_TIMEOUT_MS - 500);
  const early = new Set(calls.map(readPath));

  await clock.advance(READ_TIMEOUT_MS + 1000);
  const late = calls
    .map(readPath)
    .filter((read) => !early.has(read) && !read.startsWith("/api/v1/logos/"));
  expect(late).toEqual([]);
});

// breakGateway answers every request, gateway read or not, with a server
// error, so no page can stand on a read that happened to succeed.
function breakGateway() {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => json({ error: { message: "synthetic failure", type: "server_error" } }, 500)),
  );
}

// A failed read is a state the page names with a retry. No route shows an
// empty list, a blank area, or its skeleton for good in its place.
test.each(ROUTES)("with every read failing, %s names the failed read", async (path) => {
  breakGateway();
  openConsole(path);

  await waitFor(() => expect(couldNotLoad()).toBe(true));
  expect(screen.getAllByRole("button", { name: "Try again" }).length).toBeGreaterThan(0);
});

// A count stands for a read that answered. With the catalog read failed,
// the models toolbar states no "0 of 0 models" beside the failure.
test("with every read failing, the models list shows no count", async () => {
  breakGateway();
  openConsole("/models");

  await waitFor(() => expect(couldNotLoad()).toBe(true));
  expect(screen.queryByText(/ of .* models$/)).toBeNull();
});

// failGateway answers every gateway read with a server error and counts the
// reads of each path.
// failGateway counts each read by its path and the names of its parameters.
// Two reads can share a path, such as the last day and the day before of
// activity, and a read's values, such as a window's start, change with the
// clock, so the names alone tell one read from another.
function failGateway() {
  const counts = new Map<string, number>();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = new URL(String(input), "http://localhost");
      const path = url.pathname;
      const read = [path, ...[...url.searchParams.keys()].sort()].join(" ");
      counts.set(read, (counts.get(read) ?? 0) + 1);
      if (!path.startsWith("/api/v1/")) return json({});
      return json({ error: { message: "synthetic failure", type: "server_error" } }, 500);
    }),
  );
  return counts;
}

// A gateway that fails every read gets each read a bounded number of times.
// A page that swapped to its skeleton when a failed read ran again would
// mount, read again, and loop for as long as the gateway fails.
test.each(PAGES)("with every read failing, %s reads each path a bounded number of times", async (path) => {
  const counts = failGateway();
  openConsole(path);
  await screen.findByRole("navigation", { name: "Console" });
  await new Promise((resolve) => setTimeout(resolve, 1000));

  const looping = [...counts].filter(([, reads]) => reads > 3);
  expect(looping).toEqual([]);
});

// A read that outlives the bound fails, and the page shows the failure with
// a retry rather than its skeleton for good. The page mounts over reads its
// loader and its placeholder just made, and it does not wait one more full
// bound for any of them.
test("a read the gateway never answers ends in a failed state after the read bound", async () => {
  const calls = hangGateway();
  const clock = fakeClock();
  openConsole("/");
  await clock.advance(500);
  expect(screen.getByRole("heading", { name: "Status: Connecting" })).toBeTruthy();

  await clock.advance(READ_TIMEOUT_MS);
  expect(screen.getByRole("heading", { name: "Status: Not ready" })).toBeTruthy();
  expect(couldNotLoad()).toBe(true);
  expect(screen.getAllByText(/did not answer within 15 seconds/).length).toBeGreaterThan(0);

  const reads = calls.length;
  await clock.advance(READ_TIMEOUT_MS);
  expect(calls.length).toBe(reads);
});

// A read that answers inside the pending threshold swaps page for page with
// no skeleton between them. The router's clock is fake while the read is in
// flight. setTimeout, Date, and performance all move together, so the
// router's pending threshold (100 ms in router.tsx) and React's own timing
// read one clock however busy the machine is. The clock stands still until
// the read's timer exists, so a read issued late still answers 50 ms after
// it starts. The clock then moves in 10 ms steps with a real turn after
// each, so React can commit a skeleton the moment the router asks for one.
// A read that answers at 110 ms fails this test.
test("a fast read moves between pages without a skeleton", async () => {
  let reads = 0;
  stubGateway({
    ...answers,
    "/api/v1/models": () => {
      reads += 1;
      return new Promise<Response>((resolve) =>
        setTimeout(() => resolve(json({ data: [MODEL] })), 50),
      );
    },
  });
  const router = openConsole("/settings");
  await screen.findByRole("heading", { name: "Settings" });
  await waitFor(() => expect(screen.queryAllByRole("status")).toHaveLength(0));

  let skeleton = false;
  const watch = new MutationObserver(() => {
    if (document.querySelector('[role="status"][aria-busy="true"]')) skeleton = true;
  });
  watch.observe(document.body, { childList: true, subtree: true });
  // realTimeout is taken before the clock is faked, so each turn lets real
  // work run while the fake clock does not move.
  const realTimeout = setTimeout;
  const turn = async () => {
    await vi.advanceTimersByTimeAsync(0);
    await new Promise((resolve) => realTimeout(resolve, 0));
  };
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date", "performance"] });
  try {
    const before = reads;
    let settled = false;
    const navigation = router.navigate({ to: "/models" }).finally(() => {
      settled = true;
    });
    for (let step = 0; reads === before && step < 500; step++) await turn();
    expect(reads).toBeGreaterThan(before);
    for (let ms = 0; ms < 50; ms += 10) {
      await vi.advanceTimersByTimeAsync(10);
      await turn();
    }
    for (let step = 0; !settled && step < 500; step++) await turn();
    expect(skeleton).toBe(false);
    expect(settled).toBe(true);
    await navigation;
  } finally {
    vi.useRealTimers();
  }
  await screen.findByText("Claude Sonnet 5");
  watch.disconnect();
  expect(skeleton).toBe(false);
});
