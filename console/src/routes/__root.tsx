import type { QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  Navigate,
  Outlet,
  redirect,
  useRouterState,
} from "@tanstack/react-router";

import { AUTH_PATH } from "@/components/auth/destination";
import { Shell } from "@/components/shell/Shell";
import { hasCredential, sessionIdentity } from "@/lib/api";
import { queries, settle } from "@/lib/queries";
import { useGatewayAccessRejected } from "@/lib/useGatewayAccess";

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
  // The admin-plane answer decides which controls a page draws, so it
  // arrives before the page does and an auditor never sees a control flash.
  loader: ({ context, location }) => {
    if (location.pathname === AUTH_PATH) return;
    return settle(context.queryClient.ensureQueryData(queries.adminAccess(sessionIdentity())));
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
      <Outlet />
    </Shell>
  );
}
