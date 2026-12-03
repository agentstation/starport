// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Button } from "./button";
import { CopyButton } from "./CopyButton";
import { FacetFilter } from "./FacetFilter";
import { DestructiveButton, GhostButton, INPUT_CLASS, PrimaryButton, RowAction } from "./Form";
import { IconButton } from "./IconButton";
import { Input } from "./input";
import { Select } from "./Select";
import { Tabs, TabsList, TabsTrigger } from "./tabs";

// DESIGN.md: every interactive target is at least 44px tall below 768px
// (the md breakpoint). The primitives own that size, so a call site gets it
// without a class of its own. jsdom evaluates no media query, so each case
// reads the class that applies below md.

const TALL = /(^| )max-md:(min-)?h-11( |$)/;
const WIDE = /(^| )max-md:min-w-11( |$)/;

afterEach(cleanup);

describe("touch targets below md", () => {
  it.each(["default", "xs", "sm", "lg"] as const)("Button size %s is 44px tall", (size) => {
    render(<Button size={size}>Save</Button>);
    expect(screen.getByRole("button").className).toMatch(TALL);
  });

  it.each(["icon", "icon-xs", "icon-sm", "icon-lg"] as const)(
    "Button size %s is 44px square",
    (size) => {
      render(<Button size={size} aria-label="Close" />);
      const button = screen.getByRole("button");
      expect(button.className).toMatch(TALL);
      expect(button.className).toMatch(WIDE);
    },
  );

  it.each(["xs", "sm", "md"] as const)("IconButton size %s is 44px square up to md", (size) => {
    render(<IconButton label="Delete" size={size} />);
    const button = screen.getByRole("button", { name: "Delete" });
    expect(button.className).toContain("max-md:min-h-11");
    expect(button.className).toMatch(WIDE);
    expect(button.className).not.toContain("max-sm:");
  });

  it("form controls and buttons are 44px tall", () => {
    render(
      <>
        <Input aria-label="Search" />
        <input aria-label="Name" className={INPUT_CLASS} />
        <Select aria-label="Window" uiSize="sm">
          <option>1h</option>
        </Select>
        <Select aria-label="Period">
          <option>Day</option>
        </Select>
        <GhostButton>Cancel</GhostButton>
        <PrimaryButton>Create</PrimaryButton>
        <DestructiveButton>Delete</DestructiveButton>
        <CopyButton text="sk-1" label="key" />
      </>,
    );
    for (const name of ["Search", "Name", "Window", "Period"]) {
      expect(screen.getByLabelText(name).className, name).toMatch(TALL);
    }
    for (const name of ["Cancel", "Create", "Delete", "Copy key"]) {
      expect(screen.getByRole("button", { name }).className, name).toMatch(TALL);
    }
  });

  it("a row action is 44px tall up to md and compact above it", () => {
    render(<RowAction onClick={() => {}}>Revoke</RowAction>);
    const action = screen.getByRole("button", { name: "Revoke" });
    expect(action.className).toMatch(/(^| )h-7( |$)/);
    expect(action.className).toMatch(TALL);
    expect(action.className).not.toMatch(/(^| )sm:h-7/);
  });

  it("a tab is 44px tall", () => {
    render(
      <Tabs defaultValue="jobs">
        <TabsList>
          <TabsTrigger value="jobs">Jobs</TabsTrigger>
        </TabsList>
      </Tabs>,
    );
    expect(screen.getByRole("tab", { name: "Jobs" }).className).toMatch(TALL);
  });

  it("a facet trigger and its clear control are 44px", () => {
    const { container } = render(
      <FacetFilter
        label="Provider"
        options={[{ value: "openai", label: "OpenAI" }]}
        selected={["openai"]}
        onChange={() => {}}
      />,
    );
    const frame = container.firstElementChild as HTMLElement;
    expect(frame.className).toMatch(TALL);
    const clear = screen.getByRole("button", { name: "Clear Provider filter" });
    expect(clear.className).toMatch(WIDE);
  });
});
