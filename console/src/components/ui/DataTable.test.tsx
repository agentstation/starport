import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  DataTable,
  DataTableFooter,
  dataColumns,
  selectionColumn,
  VIRTUAL_THRESHOLD,
} from "./DataTable";

type Item = { id: string; name: string; size: number };

const helper = dataColumns<Item>();
const columns = helper.columns([
  helper.accessor("name", {
    id: "name",
    header: "Name",
    sortFn: "alphanumeric",
    cell: ({ row }) => <a href={`/items/${row.original.id}`}>{row.original.name}</a>,
  }),
  helper.accessor("size", {
    id: "size",
    header: "Size",
    sortFn: "basic",
    meta: { align: "end" },
  }),
  helper.display({ id: "note", header: "Note", cell: () => "n" }),
]);

function items(count: number): Item[] {
  return Array.from({ length: count }, (_, index) => ({
    id: `item-${index}`,
    name: `Item ${String(index).padStart(3, "0")}`,
    size: (index * 7) % 13,
  }));
}

afterEach(() => {
  cleanup();
});

describe("DataTable", () => {
  it("cycles the sort direction and announces it through aria-sort", () => {
    render(<DataTable columns={columns} data={items(3)} getRowId={(row) => row.id} />);
    const header = screen.getByRole("columnheader", { name: /name/i });
    expect(header.getAttribute("aria-sort")).toBe("none");
    const control = screen.getByRole("button", { name: "Name" });
    fireEvent.click(control);
    expect(header.getAttribute("aria-sort")).toBe("ascending");
    fireEvent.click(control);
    expect(header.getAttribute("aria-sort")).toBe("descending");
    fireEvent.click(control);
    expect(header.getAttribute("aria-sort")).toBe("none");
    // A display column has no sort and no aria-sort.
    expect(screen.getByRole("columnheader", { name: "Note" }).getAttribute("aria-sort")).toBeNull();
  });

  it("sorts from the keyboard because the sort control is a button", () => {
    render(<DataTable columns={columns} data={items(3)} getRowId={(row) => row.id} />);
    const control = screen.getByRole("button", { name: "Size" });
    control.focus();
    expect(document.activeElement).toBe(control);
    fireEvent.click(control);
    // A numeric column sorts largest first on its first toggle.
    expect(screen.getByRole("columnheader", { name: /size/i }).getAttribute("aria-sort")).toBe(
      "descending",
    );
    const cells = screen
      .getAllByRole("row")
      .slice(1)
      .map((row) => row.querySelectorAll('[role="cell"]')[1]?.textContent);
    expect(cells).toEqual(["7", "1", "0"]);
  });

  it("activates a row with Enter and Space but not through an inner link", () => {
    const activate = vi.fn();
    render(
      <DataTable
        columns={columns}
        data={items(2)}
        getRowId={(row) => row.id}
        onRowActivate={activate}
      />,
    );
    const [, first] = screen.getAllByRole("row");
    expect(first!.getAttribute("tabindex")).toBe("0");
    fireEvent.keyDown(first!, { key: "Enter" });
    fireEvent.keyDown(first!, { key: " " });
    expect(activate).toHaveBeenCalledTimes(2);
    expect(activate).toHaveBeenLastCalledWith(expect.objectContaining({ id: "item-0" }));
    fireEvent.click(screen.getByText("Item 000"));
    expect(activate).toHaveBeenCalledTimes(2);
    fireEvent.click(first!);
    expect(activate).toHaveBeenCalledTimes(3);
  });

  it("renders only the rows near the viewport past the threshold", () => {
    const count = VIRTUAL_THRESHOLD + 50;
    render(<DataTable columns={columns} data={items(count)} getRowId={(row) => row.id} />);
    const table = screen.getByRole("table");
    expect(table.getAttribute("aria-rowcount")).toBe(String(count + 1));
    const rows = screen.getAllByRole("row");
    expect(rows.length).toBeGreaterThan(1);
    expect(rows.length).toBeLessThan(count);
    expect(rows[0]!.getAttribute("aria-rowindex")).toBe("1");
    expect(rows[1]!.getAttribute("aria-rowindex")).toBe("2");
  });

  it("selects rows through the selection column", () => {
    const changed = vi.fn();
    render(
      <DataTable
        columns={[selectionColumn<Item>(), ...columns]}
        data={items(2)}
        getRowId={(row) => row.id}
        enableRowSelection
        onSelectionChange={changed}
      />,
    );
    const boxes = screen.getAllByRole("checkbox", { name: "Select row" });
    fireEvent.click(boxes[0]!);
    expect(changed).toHaveBeenLastCalledWith(["item-0"]);
    expect(screen.getAllByRole("row")[1]!.getAttribute("aria-selected")).toBe("true");
    fireEvent.click(screen.getByRole("checkbox", { name: "Select all rows" }));
    expect(changed).toHaveBeenLastCalledWith(["item-0", "item-1"]);
  });

  it("shows the empty message under the header", () => {
    render(
      <DataTable
        columns={columns}
        data={[]}
        getRowId={(row) => row.id}
        emptyMessage="No items match."
      />,
    );
    expect(screen.getByText("No items match.")).toBeTruthy();
    expect(screen.getByRole("columnheader", { name: "Note" })).toBeTruthy();
  });
});

describe("DataTable priority columns", () => {
  const priorityColumns = helper.columns([
    helper.accessor("name", { id: "name", header: "Name" }),
    helper.accessor("size", { id: "size", header: "Size", meta: { minTableWidth: 800 } }),
    helper.display({ id: "note", header: "Note", cell: () => "n" }),
  ]);

  function stubWidth(width: number) {
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
      width,
      height: 0,
      top: 0,
      left: 0,
      right: width,
      bottom: 0,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });
  }

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("hides a column whose minTableWidth the table does not reach", () => {
    stubWidth(600);
    render(<DataTable columns={priorityColumns} data={items(2)} getRowId={(row) => row.id} />);
    expect(screen.queryByRole("columnheader", { name: /size/i })).toBeNull();
    expect(screen.getByRole("columnheader", { name: /name/i })).toBeTruthy();
    const cells = screen.getAllByRole("row")[1]?.querySelectorAll('[role="cell"]');
    expect(cells?.length).toBe(2);
  });

  it("shows every column when the table is wide enough or unmeasured", () => {
    stubWidth(900);
    render(<DataTable columns={priorityColumns} data={items(2)} getRowId={(row) => row.id} />);
    expect(screen.getByRole("columnheader", { name: /size/i })).toBeTruthy();
    cleanup();
    stubWidth(0);
    render(<DataTable columns={priorityColumns} data={items(2)} getRowId={(row) => row.id} />);
    expect(screen.getByRole("columnheader", { name: /size/i })).toBeTruthy();
  });
});

describe("DataTable priority tiers", () => {
  // Four 200px columns: Name always shows, Region and Zone are tier 2,
  // Owner is tier 1. A narrow table drops tier 2 first, whole.
  const tierColumns = helper.columns([
    helper.accessor("name", { id: "name", header: "Name", size: 200 }),
    helper.display({ id: "region", header: "Region", size: 200, meta: { priority: 2 }, cell: () => "r" }),
    helper.display({ id: "zone", header: "Zone", size: 200, meta: { priority: 2 }, cell: () => "z" }),
    helper.display({ id: "owner", header: "Owner", size: 200, meta: { priority: 1 }, cell: () => "o" }),
  ]);

  function headers(width: number) {
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
      width,
      height: 0,
      top: 0,
      left: 0,
      right: width,
      bottom: 0,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });
    render(<DataTable columns={tierColumns} data={items(2)} getRowId={(row) => row.id} />);
    const names = screen.getAllByRole("columnheader").map((header) => header.textContent);
    const cells = screen.getAllByRole("row")[1]?.querySelectorAll('[role="cell"]').length;
    cleanup();
    vi.restoreAllMocks();
    return { names, cells };
  }

  it("shows every tier when the declared sizes fit or the table is unmeasured", () => {
    expect(headers(800).names).toEqual(["Name", "Region", "Zone", "Owner"]);
    expect(headers(0).names).toEqual(["Name", "Region", "Zone", "Owner"]);
  });

  it("drops the highest tier whole before a lower one", () => {
    // 800px declared in 700px: tier 2 goes, both columns, though one would do.
    expect(headers(700)).toEqual({ names: ["Name", "Owner"], cells: 2 });
    expect(headers(400).names).toEqual(["Name", "Owner"]);
  });

  it("drops the last tier when one tier is not enough, and keeps unranked columns", () => {
    expect(headers(390)).toEqual({ names: ["Name"], cells: 1 });
    expect(headers(120).names).toEqual(["Name"]);
  });
});

describe("DataTable touch size", () => {
  // Below 768px (DESIGN.md) a focusable row and a sort header are 44px
  // touch targets; the wide layout keeps the 40px dense row.

  function stubPhone(phone: boolean) {
    vi.stubGlobal(
      "matchMedia",
      (query: string) =>
        ({
          matches: phone && query === "(max-width: 767px)",
          media: query,
          addEventListener: () => {},
          removeEventListener: () => {},
        }) as unknown as MediaQueryList,
    );
  }

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("gives rows and sort headers a 44px height below md", () => {
    render(
      <DataTable columns={columns} data={items(2)} getRowId={(row) => row.id} onRowActivate={() => {}} />,
    );
    const [head, row] = screen.getAllByRole("row");
    expect(head!.className).toMatch(/(^| )h-10( |$)/);
    expect(head!.className).toContain("max-md:h-11");
    expect(row!.className).toMatch(/(^| )min-h-10( |$)/);
    expect(row!.className).toContain("max-md:min-h-11");
    expect(row!.getAttribute("tabindex")).toBe("0");

    const sort = screen.getByRole("button", { name: /name/i });
    expect(sort.className).toMatch(/(^| )h-10( |$)/);
    expect(sort.className).toContain("max-md:h-11");
    expect(screen.getByRole("columnheader", { name: /note/i }).className).toContain("max-md:h-11");
  });

  it.each([
    [true, "44px"],
    [false, "40px"],
  ])("places virtual rows at the touch height when phone is %s", (phone, height) => {
    stubPhone(phone);
    render(<DataTable columns={columns} data={items(VIRTUAL_THRESHOLD + 50)} getRowId={(row) => row.id} />);
    const row = screen.getAllByRole("row")[1]!;
    expect(row.style.getPropertyValue("--row-height")).toBe(height);
  });
});

describe("DataTableFooter", () => {
  it("states the loaded count, the bound, and the way to the rest", () => {
    const more = vi.fn();
    render(
      <DataTableFooter
        loaded={100}
        unit={{ one: "record", other: "records" }}
        bound={100}
        hasMore
        onLoadMore={more}
        loadLabel="Load older records"
      />,
    );
    expect(screen.getByTestId("table-footer").textContent).toBe("100 records loaded · 100 per request");
    fireEvent.click(screen.getByRole("button", { name: "Load older records" }));
    expect(more).toHaveBeenCalledTimes(1);
  });

  it("names the rows past the bound when the route cannot page", () => {
    render(
      <DataTableFooter loaded={1} unit={{ one: "file", other: "files" }} bound={1000} hasMore />,
    );
    expect(screen.getByTestId("table-footer").textContent).toBe("1 file loaded · 1,000 per request · more exist past the bound");
    expect(screen.queryByRole("button")).toBeNull();
  });
});
