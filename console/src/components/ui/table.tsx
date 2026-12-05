import type * as React from "react";

import { cn } from "@/lib/utils";

// Table is the plain table for a short list that needs no sort, filter, or
// virtual scroll: a page of files, jobs, members, or price changes. A long
// or interactive list uses DataTable instead.
//
// These parts own every visual decision: the bordered panel, the header row
// type, the hairline between rows, the cell padding, and the cell type. A
// call site picks a density and a cell kind and adds only layout, such as
// alignment, width, or whitespace. The starport/table-primitive lint rule
// keeps raw table elements inside this directory.

type TableDensity = "default" | "compact";

// The density sits on the table element, and each cell reads it through the
// table group, so a call site sets it once. Default is the DESIGN.md dense
// row (10px 16px cells); compact fits a table inside a card or sheet.
// Below 768 px, where the content gutters drop to 16 px, each cell gives up
// 4 px of side padding (12px default, 8px compact), so a table of four or
// five columns fits a 390 px screen without a sideways scroll.
const cellPadding =
  "px-4 py-2.5 max-md:px-3 group-data-[density=compact]/table:px-3 group-data-[density=compact]/table:py-2 max-md:group-data-[density=compact]/table:px-2";

function Table({
  className,
  density = "default",
  ...props
}: React.ComponentProps<"table"> & { density?: TableDensity }) {
  return (
    <div
      data-slot="table-container"
      className="relative w-full overflow-x-auto rounded-md border border-border-1 bg-bg-panel"
    >
      <table
        data-slot="table"
        data-density={density}
        className={cn("group/table w-full border-collapse text-sm", className)}
        {...props}
      />
    </div>
  );
}

function TableHeader({ className, ...props }: React.ComponentProps<"thead">) {
  return <thead data-slot="table-header" className={cn(className)} {...props} />;
}

// The last body row drops its hairline, because the panel border closes
// the table.
function TableBody({ className, ...props }: React.ComponentProps<"tbody">) {
  return (
    <tbody
      data-slot="table-body"
      className={cn("[&_tr:last-child]:border-0", className)}
      {...props}
    />
  );
}

function TableRow({ className, ...props }: React.ComponentProps<"tr">) {
  return (
    <tr
      data-slot="table-row"
      className={cn("border-b border-border-1", className)}
      {...props}
    />
  );
}

// TableHead is a column header, so it carries scope="col" unless the call
// site names another scope. A numeric column aligns its header right, over
// its figures.
function TableHead({
  className,
  numeric = false,
  scope = "col",
  ...props
}: React.ComponentProps<"th"> & { numeric?: boolean }) {
  return (
    <th
      data-slot="table-head"
      scope={scope}
      className={cn(
        cellPadding,
        "text-xs font-medium text-text-3",
        numeric ? "text-right" : "text-left",
        className,
      )}
      {...props}
    />
  );
}

// A cell kind sets the type of the cell; a tone sets its color.
//   text     body copy, such as a name or a filename
//   meta     small secondary copy, such as a time or a purpose
//   code     an identifier in the monospace face
//   control  a pill, a button, or rich content that sets its own type
// A numeric cell aligns right with tabular figures.
type TableCellKind = "text" | "meta" | "code" | "control";
type TableCellTone = "primary" | "secondary" | "muted" | "error";

const KIND_CLASS: Record<TableCellKind, string> = {
  text: "",
  meta: "text-xs",
  code: "font-mono text-xs",
  control: "",
};

const KIND_TONE: Record<TableCellKind, TableCellTone | undefined> = {
  text: "secondary",
  meta: "muted",
  code: "secondary",
  control: undefined,
};

const TONE_CLASS: Record<TableCellTone, string> = {
  primary: "text-text-1",
  secondary: "text-text-2",
  muted: "text-text-3",
  error: "text-error",
};

function TableCell({
  className,
  kind = "text",
  tone,
  numeric = false,
  ...props
}: React.ComponentProps<"td"> & {
  kind?: TableCellKind;
  tone?: TableCellTone;
  numeric?: boolean;
}) {
  const resolved = tone ?? KIND_TONE[kind];
  return (
    <td
      data-slot="table-cell"
      className={cn(
        cellPadding,
        KIND_CLASS[kind],
        resolved && TONE_CLASS[resolved],
        numeric && "text-right tabular-nums",
        className,
      )}
      {...props}
    />
  );
}

export { Table, TableBody, TableCell, TableHead, TableHeader, TableRow };
export type { TableCellKind, TableCellTone, TableDensity };
