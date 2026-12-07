import { useQuery, type QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  Navigate,
  Outlet,
  redirect,
  useRouterState,
} from "@tanstack/react-router";
import { useSyncExternalStore, type ReactNode } from "react";

import { AUTH_PATH } from "@/components/auth/destination";
import { RoutePending } from "@/components/shell/RouteStates";
import { Shell } from "@/components/shell/Shell";
import { hasCredential, onCredentialChange, sessionIdentity } from "@/lib/api";
import { queries } from "@/lib/queries";
import { useGatewayAccess, useGatewayAccessRejected } from "@/lib/useGatewayAccess";

// Route loaders and page components share this query client.
export type RouterContext = { queryClient: QueryClient };

export const Route = createRootRouteWithContext<RouterContext>()({
  // Protect deployment routes before their loaders run. The access page does
  // not require a console session. The gateway serves the documentation as
  // static pages under /docs/, outside this router.
  beforeLoad: ({ location }) => {
    if (location.pathname === AUTH_PATH) return;
    if (hasCredential()) return;
    // location.href is the path with its search and hash, so a reader who
    // followed a deep link comes back to it rather than to the overview.
    throw redirect({ to: AUTH_PATH, search: { next: location.href } });
  },
  // The admin-plane answer decides which controls a page draws. The loader
  // starts that read and does not wait for it: the shell paints at once, and
  // AccessGate holds only the page until the answer arrives.
  loader: ({ context, location }) => {
    if (location.pathname === AUTH_PATH) return;
    void context.queryClient.prefetchQuery(queries.adminAccess(sessionIdentity()));
  },
  component: RootLayout,
});

function RootLayout() {
  const location = useRouterState({ select: (state) => state.location });
  const rejected = useGatewayAccessRejected();

  if (location.pathname === AUTH_PATH) {
    return <Outlet />;
  }
  // Recheck access before the shell mounts during a public-to-protected
  // transition. Rejected credentials also require recovery between navigations.
  if (rejected || !hasCredential()) {
    return <Navigate to={AUTH_PATH} search={{ next: location.href }} replace />;
  }
  return (
    <Shell>
      <AccessGate>
        <Outlet />
      </AccessGate>
    </Shell>
  );
}

// AccessGate shows the route skeleton in place of the page until the gateway
// first says whether this credential writes the admin plane, so an auditor
// never sees a control flash. The shell around it does not wait, and the
// route loaders run beside this read. A failed or timed out read shows the
// page: the gateway refuses a write the credential does not hold, whatever
// the page draws.
//
// The page mounts hidden behind the skeleton rather than after it, so its
// own reads start beside this one. A page that mounted only once the answer
// came would start its reads one full read bound late when the gateway does
// not answer, and the reader would wait two bounds for the failure. The
// hidden page keeps its place in the tree, so showing it does not mount it
// again, and a skeleton that reads what the page reads hands its reads to
// the page rather than dropping them.
//
// The gate holds for the first answer only. A read that failed and runs
// again has no data, so it is pending once more. Holding the page then would
// hide it, and the reader would lose a page that was already on screen.
//
// The wrapper adds one element between the shell and the page. It has no box
// (display: contents), but CSS selectors still count it. The data-access-gate
// attribute tells the shell to look through it, so the chip clearance pads
// the first row of the page and not the full page.
function AccessGate({ children }: { children: ReactNode }) {
  const access = useGatewayAccess();
  const session = useSyncExternalStore(onCredentialChange, sessionIdentity);
  const read = useQuery({ ...queries.adminAccess(session), enabled: access });
  const unanswered = read.isPending && read.errorUpdateCount === 0;
  const holding = unanswered && read.fetchStatus !== "idle";
  return (
    <>
      {holding && <RoutePending />}
      <div hidden={holding} data-access-gate className="contents">
        {children}
      </div>
    </>
  );
}
