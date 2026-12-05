import { CircleSlash, LoaderCircle, Lock } from "lucide-react";
import type { RefObject } from "react";

import {
  UNAUTHORIZED_SENTENCE,
  type CatalogAdminRead,
  type CatalogSummaryRead,
} from "@/components/shell/CatalogSummary";
import { Pill } from "@/components/ui/Pill";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatAge } from "@/lib/format";
import { cn } from "@/lib/utils";

// CatalogChip is the one catalog indicator of the console. It sits in the
// shell, so every route carries it, and it holds one element for each status
// concept the reader can act on. A concept never shares a glyph with another
// one: usability, authorization, and freshness each own their element, and the
// three operator concepts — degradation, fallback, and a source this gateway
// could not read — each own a pill of their own beside them. Work in flight
// adds an icon and never replaces the dot.
//
// A healthy catalog deserves almost no attention, so the healthy chip is a
// small dot, the word Catalog, and an age. The generation lives in the panel's
// identity section, where a reader who needs to quote it can copy it.

// CatalogVerdict is what the chip states about freshness. The server grades
// the age and the console reads the grade. This console holds no age rule of
// its own.
export type CatalogVerdict = "fresh" | "stale" | "unknown";

// verdictOf maps the server grade onto the two verdicts the chip draws. The
// gateway grades a catalog current, warn, critical, or unknown. Warn and
// critical are both stale to a reader, who acts the same way for each.
export function verdictOf(freshness: string | undefined): CatalogVerdict {
  if (freshness === "current") return "fresh";
  if (freshness === "warn" || freshness === "critical") return "stale";
  return "unknown";
}

// CatalogPosture is the one state the chip leads with. The three are
// exclusive: a session that cannot read the catalog learns nothing about its
// freshness, and a gateway with no catalog has no freshness to state.
export type CatalogPosture = "authorization" | "unusable" | "catalog";

function readFailed(read: CatalogSummaryRead): boolean {
  return read.error !== null && read.error !== undefined;
}

export function postureOf(read: CatalogSummaryRead): CatalogPosture {
  if (read.refused) return "authorization";
  if (readFailed(read)) return "unusable";
  if (read.summary !== undefined && read.summary.usable === false) return "unusable";
  return "catalog";
}

// CatalogAlerts are the operator states the chip raises beside the dot. An
// admin session reads them from the catalog status; any other session raises
// none.
export type CatalogAlerts = {
  degraded: boolean;
  fallback: boolean;
  sourceDown: boolean;
};

const NO_ALERTS: CatalogAlerts = { degraded: false, fallback: false, sourceDown: false };

export function alertsOf(read: CatalogSummaryRead, admin: CatalogAdminRead): CatalogAlerts {
  if (!admin.admin) return NO_ALERTS;
  const status = admin.status;
  return {
    degraded: status?.snapshot?.degraded === true,
    fallback: (status?.runtime?.fallback ?? read.summary?.fallback) === true,
    // Only the source this gateway read itself raises the source pill. A
    // problem the upstream reported about its own sources belongs to the hop
    // chain in the panel, not to the chip.
    sourceDown: status?.source_health === "unavailable",
  };
}

// chipSentence is the accessible name of the chip and the text of its tooltip.
// The small-screen control shows the glyph alone, so this sentence carries the
// label, the age, the verdict, and each raised pill for a reader who cannot
// see them.
export function chipSentence(read: CatalogSummaryRead, alerts: CatalogAlerts = NO_ALERTS): string {
  const posture = postureOf(read);
  if (posture === "authorization") return UNAUTHORIZED_SENTENCE;
  if (posture === "unusable") {
    // A failed read says nothing about the catalog itself. Only a summary that
    // reports the catalog as unusable states that none is available.
    if (readFailed(read)) {
      return "The catalog is unavailable: the console could not read its state from the gateway. Open the catalog panel.";
    }
    return "No catalog is available. Open the catalog panel.";
  }
  if (read.summary === undefined) return "The catalog state is loading.";
  const verdict = verdictOf(read.summary.freshness);
  const age = formatAge(read.summary.age_seconds);
  // The age and each raised state are one clause each. Fresh is said only
  // when nothing else is raised, so the sentence never calls the catalog
  // fresh and degraded at once.
  const states = [
    verdict === "stale" ? "stale" : "",
    verdict === "unknown" ? "freshness unknown" : "",
    alerts.degraded ? "sources degraded" : "",
    alerts.fallback ? "fallback catalog in use" : "",
    alerts.sourceDown ? "catalog source down" : "",
  ].filter(Boolean);
  const state = states.length > 0 ? states.join(", ") : "fresh";
  return `Catalog ${age} old, ${state}. Open the catalog panel.`;
}

// DotTone is the one state the dot draws. Freshness sets it, and a raised
// pill can only make it worse, so the dot never reads healthy beside a pill
// that does not.
export type DotTone = "ok" | "warning" | "error" | "unknown";

export function dotToneOf(verdict: CatalogVerdict, alerts: CatalogAlerts): DotTone {
  if (alerts.sourceDown) return "error";
  if (alerts.degraded || alerts.fallback || verdict === "stale") return "warning";
  return verdict === "fresh" ? "ok" : "unknown";
}

// FreshnessDot reports liveness. A dot in a warning or error tone carries a
// short exclamation mark inside it, so the state reads without color alone.
// data-verdict keeps the freshness the server graded; data-tone is what the
// dot draws.
function FreshnessDot({ verdict, tone }: { verdict: CatalogVerdict; tone: DotTone }) {
  return (
    <span
      data-testid="catalog-freshness-dot"
      data-verdict={verdict}
      data-tone={tone}
      aria-hidden="true"
      className={cn(
        "inline-flex size-2.5 shrink-0 items-center justify-center rounded-full text-2xs font-bold leading-none",
        tone === "ok" && "bg-success text-bg-canvas",
        tone === "warning" && "bg-warning text-bg-canvas",
        tone === "error" && "bg-error text-bg-canvas",
        tone === "unknown" && "bg-border-2 text-text-3",
      )}
    >
      {tone === "warning" || tone === "error" ? "!" : ""}
    </span>
  );
}

export type CatalogChipProps = {
  read: CatalogSummaryRead;
  admin: CatalogAdminRead;
  open: boolean;
  onToggle: () => void;
  // small draws the 44 px icon control of the small-screen top bar. The wide
  // chip is 32 px tall and carries its text.
  small?: boolean;
  chipRef?: RefObject<HTMLButtonElement | null>;
};

export function CatalogChip({ read, admin, open, onToggle, small, chipRef }: CatalogChipProps) {
  const posture = postureOf(read);
  const alerts = alertsOf(read, admin);
  const { degraded, fallback, sourceDown } = alerts;
  const sentence = chipSentence(read, alerts);
  const summary = read.summary;
  const verdict = verdictOf(summary?.freshness);
  const working = admin.admin && admin.working !== undefined;

  const glyph =
    posture === "authorization" ? (
      <Lock data-testid="catalog-authorization-glyph" aria-hidden="true" className="size-3.5 text-text-3" />
    ) : posture === "unusable" ? (
      <CircleSlash data-testid="catalog-unusable-glyph" aria-hidden="true" className="size-3.5 text-error" />
    ) : (
      <FreshnessDot verdict={verdict} tone={dotToneOf(verdict, alerts)} />
    );

  // A read that failed says the catalog is unavailable to this console. It
  // never claims the gateway has no catalog, which it cannot know.
  const label =
    posture !== "unusable" ? "Catalog" : readFailed(read) ? "Catalog unavailable" : "No catalog";

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            ref={chipRef}
            data-testid="catalog-chip"
            data-posture={posture}
            aria-label={sentence}
            aria-expanded={open}
            onClick={onToggle}
            // A button opens on Enter and on Space. Both are handled here and
            // the default is prevented, so the browser does not also
            // synthesize a click and close what the key just opened, and
            // Space never scrolls the page under the panel.
            onKeyDown={(event) => {
              if (event.key !== "Enter" && event.key !== " ") return;
              event.preventDefault();
              onToggle();
            }}
            className={cn(
              "inline-flex items-center justify-center rounded-full border border-border-2 bg-bg-raised text-xs text-text-2 transition-colors duration-150 ease-standard hover:border-border-1",
              small ? "size-11" : "h-8 gap-2 px-3",
            )}
          />
        }
      >
        {glyph}
        {!small && (
          <>
            <span data-testid="catalog-label">{label}</span>
            {posture === "catalog" && summary !== undefined && (
              <span data-testid="catalog-age" className="text-text-3">
                {formatAge(summary.age_seconds)}
              </span>
            )}
            {degraded && (
              <span data-testid="catalog-degraded-pill">
                <Pill tone="warning">Degraded</Pill>
              </span>
            )}
            {fallback && (
              <span data-testid="catalog-fallback-pill">
                <Pill tone="warning">Fallback</Pill>
              </span>
            )}
            {sourceDown && (
              <span data-testid="catalog-source-down-pill">
                <Pill tone="error">Source down</Pill>
              </span>
            )}
            {working && (
              <LoaderCircle
                data-testid="catalog-activity-icon"
                aria-hidden="true"
                className="size-3.5 animate-spin text-text-3 motion-reduce:animate-none"
              />
            )}
          </>
        )}
      </TooltipTrigger>
      <TooltipContent>{sentence}</TooltipContent>
    </Tooltip>
  );
}
