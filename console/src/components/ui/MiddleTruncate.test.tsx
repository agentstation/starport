// @vitest-environment jsdom
import { cleanup, render } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { MiddleTruncate } from "./MiddleTruncate";

// An ID truncates as head…tail: the head takes the ellipsis, the tail stays
// whole, and the full value stays in the title and the text.

afterEach(cleanup);

function parts(container: HTMLElement) {
  const root = container.querySelector('[data-slot="middle-truncate"]') as HTMLElement;
  const [head, tail] = [...root.children] as HTMLElement[];
  return { root, head, tail };
}

test("a long ID keeps its tail whole and lets the head take the ellipsis", () => {
  const { container } = render(<MiddleTruncate value="STARPORT_02EHX4Q9W8M2N7C5KW" />);
  const { root, head, tail } = parts(container);

  expect(root.getAttribute("title")).toBe("STARPORT_02EHX4Q9W8M2N7C5KW");
  expect(root.textContent).toBe("STARPORT_02EHX4Q9W8M2N7C5KW");
  expect(root.getAttribute("class")).toContain("font-mono");
  expect(head?.textContent).toBe("STARPORT_02EHX4Q9W8M2N7");
  expect(head?.getAttribute("class")).toContain("truncate");
  expect(tail?.textContent).toBe("C5KW");
  expect(tail?.getAttribute("class")).toContain("shrink-0");
});

test("the tail length is the caller's choice", () => {
  const { container } = render(<MiddleTruncate value="anthropic/claude-sonnet-5-5-20261101" tail={8} mono={false} />);
  const { root, tail } = parts(container);

  expect(tail?.textContent).toBe("20261101");
  expect(root.getAttribute("class")).not.toContain("font-mono");
});

test("a short value is one span with no split", () => {
  const { container } = render(<MiddleTruncate value="gpt-5" />);
  const { root, head, tail } = parts(container);

  expect(root.getAttribute("title")).toBe("gpt-5");
  expect(head?.textContent).toBe("gpt-5");
  expect(tail).toBeUndefined();
});
