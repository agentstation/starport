// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { ThreadList } from "./ThreadList";
import type { Conversation } from "@/lib/chatStore";

afterEach(cleanup);

const CONVERSATION: Conversation = {
  id: "c1",
  title: "Release notes",
  model: "openai/gpt-4o",
  params: {
    system: "",
    temperature: null,
    maxTokens: null,
    order: "",
    only: "",
    ignore: "",
    sort: "",
    effort: "",
  },
  messages: [],
  updatedAt: Date.now(),
};

// A row's pin, rename, and delete actions showed on hover or focus only, so
// a touch screen, which has no hover, could not reach them without first
// opening the conversation. Below md and on a coarse pointer they show.
test("row actions show without hover below md and on a touch screen", () => {
  render(
    <ThreadList
      conversations={[CONVERSATION]}
      activeId={null}
      onOpen={() => {}}
      onNew={() => {}}
      onTogglePin={() => {}}
      onRename={() => {}}
      onDelete={() => {}}
    />,
  );
  const actions = screen.getByRole("button", { name: "Delete conversation" }).parentElement;
  const classes = (actions?.getAttribute("class") ?? "").split(" ");
  expect(classes).toEqual(expect.arrayContaining(["max-md:flex", "pointer-coarse:flex"]));
});
