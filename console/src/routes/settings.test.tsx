// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { openConsole, resetGateway, stubGateway } from "@/test/console";

afterEach(resetGateway);

const INFO = {
  service: "starport",
  version: "1.2.0",
  commit: "abc1234",
  build_time: "2026-09-01T00:00:00Z",
  started_at: "2026-09-01T10:00:00Z",
  uptime: "1h30m0s",
  go_version: "go1.26.5",
  os: "linux",
  arch: "arm64",
  storage: { type: "badger", relational: "sqlite", status: "connected" },
  files: { backend: "local" },
  telemetry: {
    metrics: "admin",
    traces: { endpoint_host: "otel.example.com:4318" },
    usage_export: { kind: "http", dropped: 3 },
  },
  guardrails: { checks: ["pii", "moderation"], pii_mode: "refuse", moderation_model: "omni-moderation-latest" },
  retention: { audit_seconds: 172800, files_seconds: 0, job_assets_seconds: 86400 },
};

const WEBHOOKS = {
  configured: true,
  endpoints: ["https://hooks.example.com/starport"],
  events: ["budget.exhausted", "job.completed"],
  queue: { depth: 2, capacity: 256 },
  dead_letters: 1,
};

describe("settings", () => {
  it("states each configured value with the variable that sets it", async () => {
    stubGateway({
      "/api/v1/admin/info": INFO,
      "/api/v1/admin/webhooks": WEBHOOKS,
    });
    openConsole("/settings");

    await screen.findByText("1.2.0");
    expect(screen.getByText("commit abc1234")).toBeTruthy();
    expect(screen.getByText("badger")).toBeTruthy();
    expect(screen.getByText("STARPORT_STORAGE_MODE")).toBeTruthy();
    expect(screen.getByText("sqlite")).toBeTruthy();
    expect(screen.getByText("STARPORT_STORAGE_SQL_MODE")).toBeTruthy();

    expect(screen.getByText("admin scope only")).toBeTruthy();
    expect(screen.getByText("STARPORT_TELEMETRY_METRICS")).toBeTruthy();
    expect(screen.getByText("otel.example.com:4318")).toBeTruthy();
    expect(screen.getByText("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")).toBeTruthy();
    expect(screen.getByText("HTTP receiver")).toBeTruthy();
    expect(screen.getByText("3 dropped")).toBeTruthy();
    expect(screen.getByText("STARPORT_TELEMETRY_USAGE_EXPORT")).toBeTruthy();

    expect(screen.getByText("pii → moderation")).toBeTruthy();
    expect(screen.getByText("STARPORT_GUARDRAILS_CHECKS")).toBeTruthy();
    expect(screen.getByText("refuse the request")).toBeTruthy();
    expect(screen.getByText("STARPORT_GUARDRAILS_PII_MODE")).toBeTruthy();
    expect(screen.getByText("omni-moderation-latest")).toBeTruthy();
    expect(screen.getByText("STARPORT_GUARDRAILS_MODERATION_MODEL")).toBeTruthy();

    await screen.findByText("https://hooks.example.com/starport");
    expect(screen.getByText("STARPORT_EVENTS_WEBHOOK_URLS")).toBeTruthy();
    expect(screen.getByText("STARPORT_EVENTS_WEBHOOK_SECRET")).toBeTruthy();
    expect(screen.getByText("budget.exhausted, job.completed")).toBeTruthy();
    expect(screen.getByText("2 of 256")).toBeTruthy();
    expect(screen.getByText("undelivered events waiting")).toBeTruthy();
    expect(screen.getByText("never delivered since the process started")).toBeTruthy();

    expect(screen.getByText("2 days")).toBeTruthy();
    expect(screen.getByText("STARPORT_AUDIT_RETENTION")).toBeTruthy();
    expect(screen.getByText("no expiry")).toBeTruthy();
    expect(screen.getByText("STARPORT_FILES_RETENTION")).toBeTruthy();
    expect(screen.getByText("1 day")).toBeTruthy();
    expect(screen.getByText("STARPORT_JOBS_ASSET_RETENTION")).toBeTruthy();
  });

  it("names an unstamped build and an empty webhook setup in words", async () => {
    stubGateway({
      "/api/v1/admin/info": {
        ...INFO,
        version: "dev",
        commit: "dev",
        build_time: "dev",
        telemetry: { metrics: "on", traces: null, usage_export: { kind: "off" } },
        guardrails: { checks: [], pii_mode: "redact", moderation_model: "" },
      },
      "/api/v1/admin/webhooks": {
        configured: false,
        endpoints: [],
        events: WEBHOOKS.events,
        queue: { depth: 0, capacity: 0 },
        dead_letters: 0,
      },
    });
    openConsole("/settings");

    expect((await screen.findAllByText("unstamped build")).length).toBe(2);
    expect(screen.queryByText(/commit dev/)).toBeNull();
    expect(screen.getByText("open to every caller")).toBeTruthy();
    expect(screen.getAllByText("off").length).toBe(2);
    expect(screen.getByText("none")).toBeTruthy();
    expect(screen.getByText("redact the finding")).toBeTruthy();
    await screen.findByText("none configured");
    expect(screen.getByText("Moderation model").nextElementSibling?.textContent).toBe("not set");
    expect(screen.getByText("Signing secret").nextElementSibling?.textContent).toBe("not set");
  });

  it("says the deployment sections need an admin-scoped key when the gateway refuses", async () => {
    stubGateway({
      "/api/v1/admin/info": () => new Response(JSON.stringify({ error: { message: "forbidden" } }), {
        status: 403,
        headers: { "content-type": "application/json" },
      }),
      "/api/v1/admin/webhooks": () => new Response(JSON.stringify({ error: { message: "forbidden" } }), {
        status: 403,
        headers: { "content-type": "application/json" },
      }),
    });
    openConsole("/settings");

    await screen.findByText("Reading the system state needs an admin-scoped key.");
    await waitFor(() =>
      expect(screen.getByText("Reading the webhook state needs an admin-scoped key.")).toBeTruthy(),
    );
  });

  // The section index is a list of titles beside a long page. An entry that
  // names a section the page no longer renders would jump nowhere, so each
  // one is held to a rendered section with the same title.
  it("links each section index entry to a rendered section and moves focus there", async () => {
    stubGateway({
      "/api/v1/admin/info": INFO,
      "/api/v1/admin/webhooks": WEBHOOKS,
    });
    openConsole("/settings");
    await screen.findByText("https://hooks.example.com/starport");

    const index = screen.getByRole("navigation", { name: "Settings sections" });
    const entries = within(index).getAllByRole("link");
    expect(entries).toHaveLength(12);
    for (const entry of entries) {
      const id = entry.getAttribute("href")?.slice(1) ?? "";
      const section = document.getElementById(id);
      expect(section?.tagName).toBe("SECTION");
      expect(section?.querySelector("h2")?.textContent).toBe(entry.textContent);
    }

    fireEvent.click(within(index).getByRole("link", { name: "Webhooks" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { level: 2, name: "Webhooks" }));
  });

  it("issues the SCIM token once and rotates it behind a confirmation", async () => {
    let tokens: { id: string; name: string; active: boolean; created_at: string }[] = [];
    let rotations = 0;
    stubGateway({
      "/api/v1/admin/scim": () =>
        new Response(
          JSON.stringify({ configured: true, base_url: "https://gateway.example.com/scim/v2", tokens }),
          { headers: { "content-type": "application/json" } },
        ),
      "/api/v1/admin/scim/token": () => {
        rotations += 1;
        const token = { id: `scim-${rotations}`, name: "scim", active: true, created_at: "2026-09-01T10:00:00Z" };
        tokens = [token];
        return new Response(
          JSON.stringify({ token, secret: `STARPORT_SECRET_${rotations}`, base_url: "https://gateway.example.com/scim/v2" }),
          { status: 201, headers: { "content-type": "application/json" } },
        );
      },
    });
    openConsole("/settings");

    await screen.findByText("https://gateway.example.com/scim/v2");
    expect(screen.getByTestId("scim-token-state").textContent).toBe("not issued");
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
    await screen.findByText("STARPORT_SECRET_1");
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByText("STARPORT_SECRET_1")).toBeNull());
    await waitFor(() => expect(screen.getByTestId("scim-token-state").textContent).toMatch(/^issued/));

    fireEvent.click(screen.getByRole("button", { name: "Rotate token" }));
    await screen.findByText(/The current token stops working at once/);
    expect(rotations).toBe(1);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Rotate token" }));
    await screen.findByText("STARPORT_SECRET_2");
    expect(rotations).toBe(2);
  });

  it("states that provisioning needs an identity provider", async () => {
    stubGateway({ "/api/v1/admin/scim": { configured: false, base_url: "", tokens: [] } });
    openConsole("/settings");

    await screen.findByText(/Provisioning is unavailable until an identity provider is configured/);
    expect(screen.queryByRole("button", { name: "Create token" })).toBeNull();
  });

  // The auditor role reads the admin plane and changes nothing, so the
  // section states the token and leaves out the create and rotate controls.
  it("shows an auditor the SCIM token state without a control that changes it", async () => {
    stubGateway({
      "/api/v1/auth/access": { admin_access: "read" },
      "/api/v1/admin/scim": {
        configured: true,
        base_url: "https://gateway.example.com/scim/v2",
        tokens: [{ id: "scim-1", name: "scim", active: true, created_at: "2026-09-01T10:00:00Z" }],
      },
    });
    openConsole("/settings");

    await screen.findByText("https://gateway.example.com/scim/v2");
    expect(screen.getByTestId("scim-token-state").textContent).toMatch(/^issued/);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Rotate token" })).toBeNull());
    expect(screen.queryByRole("button", { name: "Create token" })).toBeNull();
  });

  // C9: a long mono value or variable must not push the page past a phone
  // screen. The fact grid lets its value column shrink below its content,
  // and the value and variable wrap anywhere. jsdom has no layout, so this
  // holds the class contract; the 390 capture proves the width.
  it("lets a fact value shrink and wrap so a long variable cannot widen the page", async () => {
    stubGateway({
      "/api/v1/admin/info": INFO,
      "/api/v1/admin/webhooks": WEBHOOKS,
    });
    openConsole("/settings");

    const variable = await screen.findByText("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT");
    const grid = variable.closest("dl");
    expect(grid?.className).toContain("grid-cols-[auto_minmax(0,1fr)]");
    expect(grid?.className).toContain("@2xl:grid-cols-[auto_minmax(0,1fr)_auto]");
    expect(variable.className.split(/\s+/)).toContain("wrap-anywhere");
    const value = screen.getByText("otel.example.com:4318");
    expect(value.className.split(/\s+/)).toContain("wrap-anywhere");
  });
});
