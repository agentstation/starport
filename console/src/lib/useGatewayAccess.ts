import { useQuery } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";

import { hasCredential, isCredentialRejected, onCredentialChange, sessionIdentity } from "./api";
import { queries } from "./queries";

// useGatewayAccessRejected reports that the gateway refused whatever this
// browser presented. It stays false until a request actually fails, so a page
// renders normally until the gateway says otherwise.
export function useGatewayAccessRejected(): boolean {
  return useSyncExternalStore(onCredentialChange, isCredentialRejected);
}

// useGatewayAccess gates the surfaces that need the gateway to answer. Access
// comes from either of two unlike things — a console session opened by
// `starport ui`, or a gateway API key pasted into this browser — and a
// credential the gateway refuses is no more usable than none at all, so both
// unusable states send the reader to the connect prompt rather than to a
// permission error.
export function useGatewayAccess(): boolean {
  return useSyncExternalStore(
    onCredentialChange,
    () => hasCredential() && !isCredentialRejected(),
  );
}

// useAdminReadOnly reports that the gateway named this credential a reader of
// the admin plane and not a writer: the auditor role. A page leaves out the
// controls that would change something. Until the answer arrives, or when
// the read fails, the controls stay, because the gateway refuses a write the
// credential does not hold whatever the console draws.
export function useAdminReadOnly(): boolean {
  const access = useGatewayAccess();
  const session = useSyncExternalStore(onCredentialChange, sessionIdentity);
  const { data } = useQuery({ ...queries.adminAccess(session), enabled: access });
  return data?.admin_access === "read";
}
