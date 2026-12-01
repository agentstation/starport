import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

// Empty is the one empty state (DESIGN.md data display): an icon, one
// sentence, one action, and a mono snippet when the fix is a command. A page
// says what is missing and the single step that fills it, in the same shape
// everywhere, so a reader learns it once.
//
// "framed" stands alone on the page ground. "inset" sits inside a card or a
// panel that already draws the frame.
export function Empty({
  icon: Icon,
  children,
  action,
  snippet,
  variant = "framed",
}: {
  icon: LucideIcon;
  // children is the one sentence: what is missing and what fills it.
  children: ReactNode;
  // action is the one control that fills the state, usually a primary button
  // or a link styled as one.
  action?: ReactNode;
  // snippet is the command that fills the state, when the fix is a command.
  snippet?: string;
  variant?: "framed" | "inset";
}) {
  return (
    <div
      data-slot="empty"
      className={cn(
        "flex flex-col items-center gap-4 px-6 py-12 text-center",
        variant === "framed" && "rounded-md border border-border-1 bg-bg-panel",
      )}
    >
      <Icon aria-hidden="true" className="size-6 text-text-3" />
      <p className="max-w-prose text-sm text-text-2">{children}</p>
      {action}
      {snippet && (
        <pre className="w-full max-w-xl overflow-x-auto rounded-sm border border-border-1 bg-bg-canvas p-3 text-left font-mono text-xs leading-relaxed text-text-2">
          {snippet}
        </pre>
      )}
    </div>
  );
}
