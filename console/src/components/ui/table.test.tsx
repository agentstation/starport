// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";

import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "./table";

// The Table parts own every plain table's styling, so a call site picks a
// density and a cell kind and adds only layout. A drift here changes every
// plain table in the console at once.

afterEach(cleanup);

function renderTable(density?: "default" | "compact") {
  render(
    <Table density={density} aria-label="Files">
      <TableHeader>
        <TableRow>
          <TableHead>Name</TableHead>
          <TableHead numeric>Size</TableHead>
          <TableHead scope="row">Row header</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <TableRow>
          <TableCell>a.txt</TableCell>
          <TableCell numeric>12 KB</TableCell>
          <TableCell kind="code" tone="error">file-1</TableCell>
        </TableRow>
      </TableBody>
    </Table>,
  );
}

test("the table sits in a scrolling bordered panel and keeps its accessible name", () => {
  renderTable();

  const table = screen.getByRole("table", { name: "Files" });
  const panel = table.parentElement?.getAttribute("class") ?? "";
  expect(panel).toContain("overflow-x-auto");
  expect(panel).toContain("border-border-1");
  expect(table.getAttribute("data-density")).toBe("default");
});

test("a column header carries scope col unless the call site names another scope", () => {
  renderTable();

  const [name, size, row] = screen.getAllByRole("columnheader").concat(screen.getAllByRole("rowheader"));
  expect(name?.getAttribute("scope")).toBe("col");
  expect(name?.getAttribute("class")).toContain("text-left");
  expect(size?.getAttribute("scope")).toBe("col");
  expect(size?.getAttribute("class")).toContain("text-right");
  expect(row?.getAttribute("scope")).toBe("row");
});

test("a cell kind sets the type, a tone overrides the kind's color, and a numeric cell aligns right", () => {
  renderTable();

  const text = screen.getByRole("cell", { name: "a.txt" }).getAttribute("class") ?? "";
  expect(text).toContain("text-text-2");

  const numeric = screen.getByRole("cell", { name: "12 KB" }).getAttribute("class") ?? "";
  expect(numeric).toContain("text-right");
  expect(numeric).toContain("tabular-nums");

  const code = screen.getByRole("cell", { name: "file-1" }).getAttribute("class") ?? "";
  expect(code).toContain("font-mono");
  expect(code).toContain("text-error");
  expect(code).not.toContain("text-text-2");
});

// Below 768 px the content gutters drop to 16 px, and a table of four or
// five columns ran 4 to 8 px past a 390 px screen. Each cell gives up 4 px
// of side padding there, in both densities, so the table fits.
test("on a phone each cell narrows its side padding in both densities", () => {
  renderTable();

  for (const cell of [
    screen.getByRole("cell", { name: "a.txt" }),
    screen.getAllByRole("columnheader")[0],
  ]) {
    const classes = cell?.getAttribute("class")?.split(/\s+/) ?? [];
    expect(classes).toContain("max-md:px-3");
    expect(classes).toContain("max-md:group-data-[density=compact]/table:px-2");
  }
});

test("a compact table tells its cells to use the compact padding", () => {
  renderTable("compact");

  expect(screen.getByRole("table").getAttribute("data-density")).toBe("compact");
  const cell = screen.getByRole("cell", { name: "a.txt" }).getAttribute("class") ?? "";
  expect(cell).toContain("group-data-[density=compact]/table:px-3");
});
