// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, test } from "vitest";

import { Field, INPUT_CLASS } from "./Form";
import { TokenInput } from "./TokenInput";

afterEach(cleanup);

test("a field with an error marks its control invalid and links the message", () => {
  render(
    <Field label="Name" hint="What people call it." error="Name is taken.">
      <input className={INPUT_CLASS} defaultValue="acme" />
    </Field>,
  );

  const input = screen.getByLabelText("Name", { selector: "input" });
  expect(input.getAttribute("aria-invalid")).toBe("true");
  const message = screen.getByRole("alert");
  expect(message.textContent).toBe("Name is taken.");
  const described = (input.getAttribute("aria-describedby") ?? "").split(" ");
  expect(described).toContain(message.id);
  expect(described).toContain(screen.getByText("What people call it.").id);
});

test("a field without an error leaves the control valid", () => {
  render(
    <Field label="Name" required>
      <input className={INPUT_CLASS} />
    </Field>,
  );

  const input = screen.getByLabelText(/Name/, { selector: "input" });
  expect(input.getAttribute("aria-invalid")).toBeNull();
  expect(input.getAttribute("aria-required")).toBe("true");
  expect(screen.queryByRole("alert")).toBeNull();
});

// A label without a for attribute labels its first labelable descendant.
// A chip input puts a remove button before its text box, so with one chip
// the button took the field's name, the text box had none, and a click on
// the label text removed the first chip.
test("a chip field keeps its name on the text box and a label click removes no chip", () => {
  function Chips() {
    const [values, setValues] = useState(["anthropic/claude"]);
    return (
      <>
        <Field label="Allowed models" hint="empty allows every model">
          <TokenInput values={values} onChange={setValues} suggest={() => []} />
        </Field>
        <output data-testid="values">{values.join(",")}</output>
      </>
    );
  }
  render(<Chips />);

  const box = screen.getByRole("combobox", { name: "Allowed models" });
  expect(screen.getByRole("button", { name: "Remove anthropic/claude" })).toBeTruthy();

  fireEvent.click(screen.getByText("Allowed models"));
  expect(screen.getByTestId("values").textContent).toBe("anthropic/claude");
  expect(document.activeElement).toBe(box);
});

// A group of controls keeps the label on its first control: the request
// limit is a number box and a window menu that names itself. The label's
// text includes the menu's value, so the box's name starts with the label.
test("a field around a group names the group's first control", () => {
  render(
    <Field label="Request limit">
      <div className="flex gap-2">
        <input type="number" className={INPUT_CLASS} />
        <select aria-label="Request window">
          <option>per minute</option>
        </select>
      </div>
    </Field>,
  );

  expect(screen.getByRole("spinbutton", { name: /^Request limit/ })).toBeTruthy();
  expect(screen.getByRole("combobox", { name: "Request window" })).toBeTruthy();
});
