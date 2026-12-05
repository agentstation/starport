import { termLabel } from "@/components/providers/OfferingState";
import { Pill, type PillTone } from "@/components/ui/Pill";
import type { ProviderRuntimeStatus } from "@/lib/api";
import { credentialExists, providerCredentialSource } from "@/lib/providerCredential";

// SourcePill is the one-word status a credential source wears (DESIGN.md:
// pills report lifecycle). The vocabulary is deliberately small: Active is
// the source requests use, Applied is stored but shadowed by an earlier
// source, Shared is a stored shared credential that pays a provider with no
// environment credential, Not set is absent, Unknown is a state the console
// could not read, and a failure state names itself. Anything
// longer than a word belongs in the row's own sentence, not the pill. The
// shared Pill owns the recipe, so a credential pill reads like every other.

export type SourceTone = PillTone;

export function SourcePill({
  label,
  tone,
  title,
}: {
  label: string;
  tone: SourceTone;
  title?: string;
}) {
  return (
    <Pill tone={tone} title={title}>
      {label}
    </Pill>
  );
}

// credentialSourcePill maps a runtime credential state onto the pill
// vocabulary. `active` marks the source requests currently use.
export function credentialSourcePill(
  state: string | undefined,
  usable: boolean,
): { label: string; tone: SourceTone } {
  if (usable) return { label: "Active", tone: "success" };
  switch (state ?? "not_configured") {
    case "not_configured":
      return { label: "Not set", tone: "neutral" };
    case "refreshing":
      return { label: "Refreshing", tone: "info" };
    case "unavailable":
      return { label: "Unavailable", tone: "warning" };
    case "denied":
      return { label: "Denied", tone: "error" };
    case "invalid":
      return { label: "Invalid", tone: "error" };
    default:
      return { label: termLabel(state), tone: "neutral" };
  }
}

export const SHARED_CREDENTIAL_TITLE =
  "A shared credential is stored. Account grants decide which accounts it serves.";

export const UNKNOWN_CREDENTIAL_TITLE =
  "The gateway could not read the shared credentials, so the console cannot tell if one pays this provider.";

// providerCredentialPill is the pill for a provider's whole credential
// posture, from providerCredentialSource. An environment credential that
// exists keeps its own pill, usable or failing, because a failing one needs
// attention even when a shared credential pays. Without one, the shared
// plane decides: Shared, Not set, or Unknown when the gateway could not
// read it.
export function providerCredentialPill(
  status: Pick<ProviderRuntimeStatus, "operator_credential" | "shared_credentials">,
): { label: string; tone: SourceTone; title?: string } {
  const credential = status.operator_credential;
  if (credentialExists(credential)) {
    return credentialSourcePill(credential?.state, credential?.usable === true);
  }
  switch (providerCredentialSource(status)) {
    case "shared":
      return { label: "Shared", tone: "neutral", title: SHARED_CREDENTIAL_TITLE };
    case "unknown":
      return { label: "Unknown", tone: "neutral", title: UNKNOWN_CREDENTIAL_TITLE };
    default:
      return credentialSourcePill(undefined, false);
  }
}
