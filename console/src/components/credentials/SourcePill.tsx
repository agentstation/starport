import { termLabel } from "@/components/providers/OfferingState";
import { Pill, type PillTone } from "@/components/ui/Pill";

// SourcePill is the one-word status a credential source wears (DESIGN.md:
// pills report lifecycle). The vocabulary is deliberately small: Active is
// the source requests use, Applied is stored but shadowed by an earlier
// source, Not set is absent, and a failure state names itself. Anything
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
