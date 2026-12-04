import { cn } from "@/lib/utils";

// MiddleTruncate shows a long identifier as head and tail when its cell is
// too narrow: STARPORT_02EH…C5KW (DESIGN.md data display). An ID differs at
// both ends, so cutting only the end would hide the part that tells two IDs
// apart. The head shrinks with an ellipsis while the tail stays whole, so
// the cut follows the width of the cell, and the full value stays in the
// title, in the text a reader selects, and in what a screen reader reads.
export function MiddleTruncate({
  value,
  tail = 4,
  mono = true,
}: {
  value: string;
  // tail is how many trailing characters always stay visible.
  tail?: number;
  mono?: boolean;
}) {
  const cut = tail > 0 && value.length > tail * 2 ? value.length - tail : value.length;
  return (
    <span
      data-slot="middle-truncate"
      title={value}
      className={cn("inline-flex max-w-full min-w-0 align-bottom", mono && "font-mono")}
    >
      <span className="truncate">{value.slice(0, cut)}</span>
      {cut < value.length && <span className="shrink-0 whitespace-pre">{value.slice(cut)}</span>}
    </span>
  );
}
