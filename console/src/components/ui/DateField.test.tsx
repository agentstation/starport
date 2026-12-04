// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeAll, expect, test, vi } from "vitest";

import { DateField, formatIsoDay, parseIsoDay } from "./DateField";

beforeAll(async () => {
  // Load the calendar dependency before measuring the field interaction.
  await import("./calendar");
});

afterEach(cleanup);

function Harness({
  initial = "",
  clearable = true,
  time = false,
  defaultTime,
}: {
  initial?: string;
  clearable?: boolean;
  time?: boolean;
  defaultTime?: string;
}) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <DateField
        value={value}
        onChange={setValue}
        placeholder="Never"
        clearable={clearable}
        time={time}
        defaultTime={defaultTime}
      />
      <output data-testid="value">{value}</output>
    </>
  );
}

test("the ISO day round-trips without a time zone shift", () => {
  const day = parseIsoDay("2026-03-01");
  expect(day?.getFullYear()).toBe(2026);
  expect(day?.getMonth()).toBe(2);
  expect(day?.getDate()).toBe(1);
  expect(formatIsoDay(day!)).toBe("2026-03-01");
  expect(parseIsoDay("")).toBeUndefined();
});

test("the trigger reads the chosen day, opens the month grid, and a pick closes it", async () => {
  render(<Harness initial="2026-09-30" />);
  const trigger = screen.getByRole("button", { name: /Sep 30, 2026/ });
  await act(async () => {
    fireEvent.click(trigger);
  });

  const grid = await screen.findByRole("grid", { name: "September 2026" });
  const day = screen
    .getAllByRole("gridcell")
    .find((cell) => cell.textContent === "15" && !cell.hasAttribute("data-outside"));
  fireEvent.click(day!.querySelector("button")!);
  expect(screen.getByTestId("value").textContent).toBe("2026-09-15");
  expect(grid.isConnected).toBe(false);
});

test("a locked field offers no clear control", () => {
  render(<Harness initial="2026-09-30" clearable={false} />);
  expect(screen.queryByRole("button", { name: "Clear date" })).toBeNull();
  cleanup();
  render(<Harness initial="2026-09-30" />);
  fireEvent.click(screen.getByRole("button", { name: "Clear date" }));
  expect(screen.getByTestId("value").textContent).toBe("");
  expect(screen.getByRole("button", { name: /Never/ })).toBeTruthy();
});

function dayCell(day: string) {
  const cell = screen
    .getAllByRole("gridcell")
    .find((candidate) => candidate.textContent === day && !candidate.hasAttribute("data-outside"));
  return cell!.querySelector("button")!;
}

async function open(name: RegExp) {
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name }));
  });
}

test("with time, the field edits an ISO instant to the minute in the reader's zone", async () => {
  render(<Harness time initial={new Date(2026, 8, 30, 21, 45).toISOString()} />);
  await open(/Sep 30, 2026.*21:45/);

  // A pick keeps the time of day and leaves the popover open for the time.
  const grid = await screen.findByRole("grid", { name: "September 2026" });
  fireEvent.click(dayCell("15"));
  expect(screen.getByTestId("value").textContent).toBe(new Date(2026, 8, 15, 21, 45).toISOString());
  expect(grid.isConnected).toBe(true);

  const field = screen.getByRole("textbox", { name: /Time/ });
  expect(field.getAttribute("type")).toBeNull();
  fireEvent.change(field, { target: { value: "08:05" } });
  expect(screen.getByTestId("value").textContent).toBe(new Date(2026, 8, 15, 8, 5).toISOString());
  expect(field.getAttribute("aria-invalid")).toBe("false");

  // A time that is not HH:MM marks the field and changes nothing.
  fireEvent.change(field, { target: { value: "25:00" } });
  expect(field.getAttribute("aria-invalid")).toBe("true");
  expect((field as HTMLInputElement).value).toBe("25:00");
  expect(screen.getByTestId("value").textContent).toBe(new Date(2026, 8, 15, 8, 5).toISOString());
});

test("with time, a day picked into an empty field takes the default time", async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(2026, 8, 10, 12, 0));
  try {
    render(<Harness time defaultTime="23:59" />);
    await open(/Never/);
    await screen.findByRole("grid", { name: "September 2026" });
    expect((screen.getByRole("textbox", { name: /Time/ }) as HTMLInputElement).value).toBe("23:59");
    fireEvent.click(dayCell("12"));
    expect(screen.getByTestId("value").textContent).toBe(new Date(2026, 8, 12, 23, 59).toISOString());
  } finally {
    vi.useRealTimers();
  }
});

test("with time, the clear control empties the instant", () => {
  render(<Harness time initial={new Date(2026, 8, 30, 21, 45).toISOString()} />);
  fireEvent.click(screen.getByRole("button", { name: "Clear date" }));
  expect(screen.getByTestId("value").textContent).toBe("");
  expect(screen.getByRole("button", { name: /Never/ })).toBeTruthy();
});

test("the trigger and the clear control are 44px tall below md", () => {
  render(<Harness initial="2026-09-30" />);
  expect(screen.getByRole("button", { name: /Sep 30, 2026/ }).className).toContain("max-md:min-h-11");
  expect(screen.getByRole("button", { name: "Clear date" }).className).toContain("max-md:size-11");
});
