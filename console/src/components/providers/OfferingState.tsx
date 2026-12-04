import { Pill, type PillTone } from "@/components/ui/Pill";

// OfferingState owns the words and the pill tone for the live state of one
// provider offering: its circuit, its routing verdict, and the catalog terms
// beside them. The model detail and the provider detail both show these
// states, so one owner keeps the two pages on one vocabulary, and no page
// shows a wire value such as half_open or not_configured.

type StateWords = { label: string; tone: PillTone };

// One circuit vocabulary (internal/availability): healthy and half_open
// admit attempts; open and unavailable reject them.
const CIRCUITS: Record<string, StateWords> = {
  healthy: { label: "Healthy", tone: "success" },
  half_open: { label: "Half open", tone: "warning" },
  open: { label: "Open", tone: "error" },
  unavailable: { label: "Unavailable", tone: "neutral" },
};

// One routing vocabulary (internal/providers/state): routable offerings carry
// a route, unroutable ones name the filter that dropped them, and unknown
// means no planning generation has covered the offering yet.
const ROUTINGS: Record<string, StateWords> = {
  routable: { label: "Routable", tone: "success" },
  unroutable: { label: "Unroutable", tone: "warning" },
  unknown: { label: "Not planned", tone: "neutral" },
};

// termLabel writes a wire term as words: "catalog_retired" reads "Catalog
// retired" and "chat-completions" reads "Chat completions". A term the
// catalog or the runtime did not report reads "Not reported", because
// "unknown" on a page reads as a value rather than as an absence.
export function termLabel(value: string | undefined): string {
  if (!value || value === "unknown") return "Not reported";
  const words = value.replaceAll(/[_-]+/g, " ").trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// NOT_CHECKED is the circuit a page shows when no credential exists for the
// provider. With no credential no request tests the circuit, so a circuit
// that reads healthy would claim a check that never ran.
export const NOT_CHECKED = "not_checked";

export function circuitWords(state: string | undefined): StateWords {
  if (state === NOT_CHECKED) return { label: "Not checked", tone: "neutral" };
  if (state === undefined) return { label: "Not reported", tone: "neutral" };
  return CIRCUITS[state] ?? { label: termLabel(state), tone: "neutral" };
}

export function routingWords(state: string | undefined): StateWords {
  return ROUTINGS[state ?? "unknown"] ?? { label: termLabel(state), tone: "neutral" };
}

// credentialExists reports whether the runtime status names a credential
// for a provider, usable or not. A denied or invalid credential still
// exists, and its circuit records the failures it met. The runtime status
// reports the environment credential alone: a page that can read the shared
// plane adds it (the provider detail does), and one that cannot reads only
// this answer.
export function credentialExists(
  credential: { state?: string; usable?: boolean } | undefined,
): boolean {
  if (!credential) return false;
  if (credential.usable) return true;
  return credential.state !== undefined && credential.state !== "not_configured";
}

export function CircuitPill({ state }: { state: string | undefined }) {
  const { label, tone } = circuitWords(state);
  return <Pill tone={tone}>{label}</Pill>;
}

export function RoutingPill({ state }: { state: string | undefined }) {
  const { label, tone } = routingWords(state);
  return <Pill tone={tone}>{label}</Pill>;
}
