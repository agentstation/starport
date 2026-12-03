import { Link, type LinkProps } from "@tanstack/react-router";
import { CircleAlert, RotateCw } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Empty } from "@/components/ui/Empty";

// QueryError is the one failed-read state (DESIGN.md data display). It names
// the resource that did not load, quotes the failure in mono, and offers the
// actions that can change the answer: "Try again", which refetches, and an
// optional fix link to the page that repairs the cause. A failed read so
// never looks like an empty result, and no page writes "Failed to load".
//
// "framed" stands alone on the page ground and "inset" sits inside a panel
// that already draws the frame; both take the Empty shape. "inline" is the
// compact alert row for a panel that shares the page with other content.
export type QueryErrorFix = { label: string; to: LinkProps["to"] };

export function QueryError({
  what,
  error,
  onRetry,
  fix,
  variant = "framed",
}: {
  // what names the missing resource: "models", "sign-in options".
  what: string;
  error?: unknown;
  // onRetry refetches the failed read, usually the query's refetch.
  onRetry?: () => void;
  fix?: QueryErrorFix;
  variant?: "framed" | "inset" | "inline";
}) {
  const message = errorMessage(error);
  const actions =
    onRetry || fix ? (
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        {onRetry && (
          <Button type="button" variant="outline" size="sm" onClick={onRetry}>
            <RotateCw aria-hidden="true" data-icon="inline-start" />
            Try again
          </Button>
        )}
        {fix && (
          <Link
            to={fix.to}
            className="inline-flex items-center text-sm text-accent-link hover:underline max-md:min-h-11"
          >
            {fix.label}
          </Link>
        )}
      </div>
    ) : undefined;

  if (variant === "inline") {
    return (
      <div
        role="alert"
        data-slot="query-error"
        className="flex items-start gap-3 rounded-md border border-border-1 bg-bg-panel p-5"
      >
        <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-error" />
        <div className="flex min-w-0 flex-col gap-2">
          <p className="text-sm font-medium text-text-1">Could not load {what}</p>
          {message && <p className="break-words font-mono text-xs text-text-3">{message}</p>}
          {actions}
        </div>
      </div>
    );
  }

  return (
    <div role="alert" data-slot="query-error">
      <Empty icon={CircleAlert} variant={variant} action={actions} snippet={message}>
        Could not load {what}.
      </Empty>
    </div>
  );
}

function errorMessage(error: unknown): string | undefined {
  if (error instanceof Error) return error.message || undefined;
  return typeof error === "string" && error ? error : undefined;
}
