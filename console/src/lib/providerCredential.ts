import type { ProviderRuntimeStatus } from "@/lib/api";

// This module owns the console's one rule for a provider's credential: does
// a credential pay this provider's requests, and which one. The runtime
// status names the environment (operator) credential alone, and the shared
// count beside it is the other operator plane. Every surface that counts,
// filters, or labels a provider by its credential reads the answer here:
// the overview counts, the providers list, the model detail, and chat.

type CredentialStatus = Pick<ProviderRuntimeStatus, "operator_credential" | "shared_credentials">;

// credentialExists reports whether the runtime status names an environment
// credential for a provider, usable or not. A denied or invalid credential
// still exists, and its circuit records the failures it met.
export function credentialExists(
  credential: { state?: string; usable?: boolean } | undefined,
): boolean {
  if (!credential) return false;
  if (credential.usable) return true;
  return credential.state !== undefined && credential.state !== "not_configured";
}

// CredentialSource names what pays a provider's requests:
//   operator  the environment credential is usable
//   shared    no usable environment credential, and at least one shared
//             credential is stored; account grants decide which accounts
//             it serves
//   none      no usable environment credential, and no shared credential
//   unknown   no usable environment credential, and the gateway could not
//             read the shared plane, so the console cannot tell
export type CredentialSource = "operator" | "shared" | "none" | "unknown";

export function providerCredentialSource(status: CredentialStatus): CredentialSource {
  if (status.operator_credential?.usable === true) return "operator";
  if (status.shared_credentials === undefined) return "unknown";
  return status.shared_credentials > 0 ? "shared" : "none";
}

// providerCredentialUsable reports whether a credential pays the provider's
// requests: true for the operator or a shared credential, false for none,
// and undefined when the shared plane was not read.
export function providerCredentialUsable(status: CredentialStatus): boolean | undefined {
  const source = providerCredentialSource(status);
  if (source === "unknown") return undefined;
  return source !== "none";
}

// providerHasCredential reports whether any credential exists for the
// provider, usable or not: an environment credential in any state, or a
// stored shared one. It is undefined when no environment credential exists
// and the shared plane was not read.
export function providerHasCredential(status: CredentialStatus): boolean | undefined {
  if (credentialExists(status.operator_credential)) return true;
  return providerCredentialUsable(status);
}
