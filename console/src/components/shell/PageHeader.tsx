import type { ReactNode } from "react";

import { TitleActions } from "@/components/shell/TitleActions";

// PageHeader is the one page header (DESIGN.md page header): a 20px title on
// the 28px line the catalog chip centers on, a one-line Text 3 description,
// and the page's primary action at the right end of the title line.
//
// It is the first row of a list page, so the shell's chip clearance lands on
// it. The actions go through TitleActions, which floats them beside the chip
// on a wide screen and leaves them in place on a phone, where the row wraps
// them below the title before the title narrows to a sliver.
//
// A detail page leads with the entity mark, follows the title with inline
// facts (its ID, a chip), and keeps a status or its own controls in place at
// the right end, because its first row is the way back, not this header.
export function PageHeader({
  title,
  description,
  actions,
  leading,
  meta,
  aside,
  children,
}: {
  title: ReactNode;
  // description is the one line under the title that says what the page holds.
  description?: ReactNode;
  // actions are the page's primary action and its title-line controls.
  actions?: ReactNode;
  // leading is the entity mark of a detail page.
  leading?: ReactNode;
  // meta follows the title on its baseline: an ID, a chip, a status.
  meta?: ReactNode;
  // aside stays in place at the right end of a detail page's header.
  aside?: ReactNode;
  // children are further lines under the description on a detail page.
  children?: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
      <div className="flex min-w-0 flex-[1_1_16rem] items-start gap-3">
        {leading}
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
            <h1 className="min-w-0 break-words text-lg font-semibold text-text-1">{title}</h1>
            {meta}
          </div>
          {description && <p className="mt-1 text-sm text-text-3">{description}</p>}
          {children}
        </div>
      </div>
      {actions && <TitleActions>{actions}</TitleActions>}
      {aside}
    </div>
  );
}
