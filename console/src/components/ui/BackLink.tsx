import { Link, type LinkProps } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import type { ReactNode } from "react";

// BackLink is the first row of a detail page: the way back to the list the
// page belongs to ("← Providers"). DESIGN.md has no breadcrumbs, so this one
// link is the whole trail. It is a list link, not a link inside a sentence,
// so it is a 44px target below 768px like every other control.
export function BackLink({ to, children }: { to: LinkProps["to"]; children: ReactNode }) {
  return (
    <Link
      to={to}
      data-slot="back-link"
      className="flex w-fit items-center gap-1.5 text-xs text-text-3 transition-colors duration-150 ease-standard hover:text-text-1 max-md:min-h-11"
    >
      <ArrowLeft aria-hidden="true" className="size-3.5" />
      {children}
    </Link>
  );
}
