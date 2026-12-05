import { useLocation, useRouter, type ErrorComponentProps } from "@tanstack/react-router";
import type { ReactNode } from "react";

import { StatusHero } from "@/components/overview/StatusHero";
import { PageHeader } from "@/components/shell/PageHeader";
import { NAV_SECTIONS } from "@/components/shell/Shell";
import { BackLink } from "@/components/ui/BackLink";
import { QueryError } from "@/components/ui/QueryError";
import {
  CardGridSkeleton,
  CardSkeleton,
  DetailSkeleton,
  LoadingStatus,
  Skeleton,
  StatSkeleton,
  TableSkeleton,
} from "@/components/ui/skeleton";

// RouteStates owns what a route shows when it has no page to show: the
// placeholder while a loader runs, the card when a loader or a render fails,
// and the page for an address that names nothing.

// TITLES maps each page path to the title its header carries. The sidebar
// labels are the page titles, so the placeholder reads them from the one
// list both share.
const TITLES = new Map<string, string>(
  NAV_SECTIONS.flatMap((section) => section.items.map((item) => [item.to, item.label] as const)),
);

// PendingHeader is the real page header with the description still loading,
// so the title is in place the moment a reader arrives and does not move
// when the page lands.
function PendingHeader({ title }: { title: string }) {
  return (
    <PageHeader title={title}>
      <Skeleton className="mt-1.5 h-4 w-80 max-w-full" />
    </PageHeader>
  );
}

// PENDING_BODIES gives each list page the skeleton its own loading state
// draws, so the page swaps placeholder for content in the same frame.
const PENDING_BODIES: Record<string, () => ReactNode> = {
  "/models": () => <TableSkeleton columns={6} rows={10} />,
  "/providers": () => <CardGridSkeleton />,
  "/authors": () => <CardGridSkeleton />,
  "/keys": () => <TableSkeleton columns={6} />,
  "/presets": () => <TableSkeleton columns={5} />,
  "/usage": () => (
    <div className="flex flex-col gap-4">
      <CardSkeleton lines={5} />
      <TableSkeleton columns={6} rows={8} />
    </div>
  ),
  "/accounts": () => <TableSkeleton columns={6} />,
  "/members": () => <TableSkeleton columns={6} />,
  "/teams": () => <TableSkeleton columns={4} />,
  "/audit": () => <TableSkeleton columns={6} rows={8} />,
  "/settings": () => (
    <div className="flex flex-col gap-4">
      <CardSkeleton lines={4} />
      <CardSkeleton lines={4} />
    </div>
  ),
};

// DETAIL_LISTS names the list each detail route belongs to, keyed by the
// first path segment, so a detail placeholder already holds its way back.
const DETAIL_LISTS: Record<string, { label: string; to: "/models" | "/providers" | "/authors" }> = {
  models: { label: "Models", to: "/models" },
  providers: { label: "Providers", to: "/providers" },
  authors: { label: "Authors", to: "/authors" },
};

function OverviewPending() {
  return (
    <div className="flex flex-col gap-4">
      <StatusHero />
      <LoadingStatus className="grid grid-cols-1 gap-4 @4xl:grid-cols-2">
        <CardSkeleton lines={4} />
        <CardSkeleton lines={4} />
      </LoadingStatus>
      <StatSkeleton />
      <CardSkeleton lines={3} />
    </div>
  );
}

// ChatPending matches the chat column: the 48 px title bar the chip sits on
// and the composer the page opens with.
function ChatPending() {
  return (
    <div className="flex h-[calc(100vh-var(--app-banner,0px))] min-w-0 flex-col">
      <div className="flex h-12 shrink-0 items-center gap-2 px-3">
        <Skeleton className="size-7" />
        <h1 className="text-lg font-semibold text-text-1">Chat</h1>
      </div>
      <LoadingStatus className="flex min-h-0 flex-1 items-center justify-center px-4">
        <div className="flex w-full max-w-[768px] flex-col items-center gap-6 pb-24">
          <Skeleton className="h-7 w-72 max-w-full" />
          <Skeleton className="h-28 w-full rounded-md" />
        </div>
      </LoadingStatus>
    </div>
  );
}

// RoutePending holds the page area while a loader runs past the router's
// pending threshold, and while the shell waits for the admin-plane answer.
// Each route gets its own header and the skeleton of its own body, so the
// placeholder already has the shape of the page it stands in for.
export function RoutePending() {
  const pathname = useLocation({ select: (location) => location.pathname });
  if (pathname === "/") return <OverviewPending />;
  if (pathname === "/chat") return <ChatPending />;
  const title = TITLES.get(pathname);
  if (title !== undefined) {
    const Body = PENDING_BODIES[pathname] ?? (() => <TableSkeleton columns={5} />);
    return (
      <div className="flex flex-col gap-6">
        <PendingHeader title={title} />
        <Body />
      </div>
    );
  }
  const list = DETAIL_LISTS[pathname.split("/")[1] ?? ""];
  if (list !== undefined) {
    return (
      <div className="flex flex-col gap-4">
        <BackLink to={list.to}>{list.label}</BackLink>
        <DetailSkeleton />
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-6">
      <LoadingStatus>
        <Skeleton className="h-7 w-48" />
      </LoadingStatus>
      <TableSkeleton columns={5} />
    </div>
  );
}

// RouteError is the last boundary before a blank page. It names the failure
// and offers one action: run the route again, which reruns its loader and
// re-renders from scratch.
export function RouteError({ error, reset }: ErrorComponentProps) {
  const router = useRouter();
  return (
    <QueryError
      what="this page"
      error={error}
      onRetry={() => {
        reset();
        void router.invalidate();
      }}
    />
  );
}

// The list a missing entity belongs to, keyed by the first path segment. An
// address outside these lists goes back to the overview.
const LISTS: Record<string, { noun: string; label: string; to: "/models" | "/providers" | "/authors" }> = {
  models: { noun: "model", label: "Models", to: "/models" },
  providers: { noun: "provider", label: "Providers", to: "/providers" },
  authors: { noun: "author", label: "Authors", to: "/authors" },
};

// RouteNotFound renders for an address the router cannot match and for a
// detail route whose loader found no record. It names what is missing and
// points at the list that holds the rest.
export function RouteNotFound() {
  const pathname = useLocation({ select: (location) => location.pathname });
  const segment = pathname.split("/")[1] ?? "";
  const list = LISTS[segment];
  const rest = decodeURIComponent(pathname.slice(segment.length + 2));
  return (
    <div className="flex flex-col gap-4">
      <BackLink to={list?.to ?? "/"}>{list?.label ?? "Overview"}</BackLink>
      <div className="flex flex-col gap-1">
        <h1 className="text-base font-semibold text-text-1">
          {list ? `No ${list.noun} at this address` : "No page at this address"}
        </h1>
        <p className="text-sm text-text-3">
          {list ? (
            <>
              The catalog has no {list.noun} named{" "}
              <span className="font-mono text-xs text-text-2">{rest}</span>.
            </>
          ) : (
            <>
              Nothing lives at <span className="font-mono text-xs text-text-2">{pathname}</span>.
            </>
          )}
        </p>
      </div>
    </div>
  );
}
