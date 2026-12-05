import type { QueryClient } from "@tanstack/react-query";

import { ApiError, type IdentityProvider } from "@/lib/api";
import { queries, settle } from "@/lib/queries";

// The people pages (members, teams) read a roster that exists only when the
// deployment configured an identity provider. Without one the gateway
// answers the roster with 503, which is a setup the page names, not a
// failure it reports. This module owns that rule for both pages.

// loadRoster is the route loader read: it asks which providers exist first
// and starts the roster read only when one does, so an unconfigured gateway
// draws no refused request.
export async function loadRoster(
  queryClient: QueryClient,
  readRoster: () => Promise<unknown>,
): Promise<void> {
  let providers: IdentityProvider[] | undefined;
  try {
    providers = await queryClient.ensureQueryData(queries.identityProviders());
  } catch {
    // The page reads the failed providers query from the cache and says so.
    return;
  }
  if (providers.length > 0) await settle(readRoster());
}

// rosterEnabled reports whether the page may request the roster: only once
// the providers answered with at least one.
export function rosterEnabled(providers: IdentityProvider[] | undefined): boolean {
  return (providers?.length ?? 0) > 0;
}

// identityMissing reports the not-configured state: no provider in the
// list, or a roster read the gateway refused with 503 because identity is
// off even though a provider was listed.
export function identityMissing(
  providers: IdentityProvider[] | undefined,
  rosterError: unknown,
): boolean {
  if (providers?.length === 0) return true;
  return rosterError instanceof ApiError && rosterError.status === 503;
}
