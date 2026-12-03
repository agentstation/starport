import { keepPreviousData, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import type { RowData, TableFeatures } from "@tanstack/react-table";
import { BarChart3, Download, Search } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Line,
  LineChart,
  ReferenceDot,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";

import { PageHeader } from "@/components/shell/PageHeader";
import {
  AXIS_TICK,
  CHART,
  ChartCard,
  ChartTip,
  CURSOR,
  USAGE_SYNC_ID,
  endpointOf,
  useChartMotion,
} from "@/components/ui/Chart";
import { CopyButton } from "@/components/ui/CopyButton";
import { DataTable, DataTableFooter, dataColumns } from "@/components/ui/DataTable";
import { Empty } from "@/components/ui/Empty";
import { GhostButton, INPUT_CLASS } from "@/components/ui/Form";
import { MiddleTruncate } from "@/components/ui/MiddleTruncate";
import { Pill } from "@/components/ui/Pill";
import { QueryError } from "@/components/ui/QueryError";
import { Select } from "@/components/ui/Select";
import { Sheet, SheetBody, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { TableSkeleton } from "@/components/ui/skeleton";
import { RelativeTime } from "@/components/ui/RelativeTime";
import {
  ApiError,
  exportActivity,
  type ActivityExportFormat,
  type ActivityFilters,
  type ActivityRecord,
} from "@/lib/api";
import { queries } from "@/lib/queries";
import {
  formatCount,
  formatMs,
  formatNanoUSD,
  niceAxis,
  providerLabel,
} from "@/lib/format";
import { RANGE_LABELS, RANGE_SECONDS, rangeOf } from "@/lib/timeRange";
import { GATEWAY_ADDED, GATEWAY_SERVICE, TIMING_BOUNDARY, timingLabel } from "@/lib/timing";
import { useGatewayAccess } from "@/lib/useGatewayAccess";
import { bucketize, describeBuckets, type Bucket } from "@/lib/usageBuckets";
import { cn } from "@/lib/utils";

const PAGE_LIMIT = 200;
// Pages fetched eagerly so the charts and counts cover the window, not
// just the first screen. Beyond this the counts report themselves as
// partial with a "+" suffix.
const AUTO_PAGES = 5;

const STATUSES = ["ok", "error", "cancelled"] as const;
// The two verdicts a guardrail leaves on a record it closed. An allowed
// turn carries no facet: it is the ordinary case.
const GUARDRAIL_VERDICTS = ["refuse", "redact"] as const;
const GUARDRAIL_LABELS: Record<(typeof GUARDRAIL_VERDICTS)[number], string> = {
  refuse: "refused",
  redact: "redacted",
};
// The status select carries both facets under one value, so a reader picks
// "refused" beside "error" instead of hunting a second control. A guardrail
// value wears this prefix to stay apart from a status.
const GUARDRAIL_OPTION = "guardrail:";

// The request stack: three steps a reader can tell apart. The legend under
// the chart carries the same three, so the encoding is on the card.
const REQUEST_SERIES = [
  { name: "ok", color: CHART.neutralStrong, opacity: 0.45 },
  { name: "cancelled", color: CHART.neutralSoft, opacity: 0.7 },
  { name: "error", color: CHART.error, opacity: 0.8 },
] as const;

const requestsOf = (bucket: Bucket) => bucket.ok + bucket.cancelled + bucket.error;

// titleOf reads the slice's own start-to-end heading from the hovered
// point, so a tooltip names the exact slice and never only its tick.
function titleOf(payload: readonly { payload?: unknown }[] | undefined, label: unknown): string {
  const bucket = payload?.[0]?.payload as Bucket | undefined;
  return bucket?.title ?? String(label ?? "");
}

// Recorded cost-unavailability reasons: an absent cost always carries
// its reason, never a silent zero.
const COST_REASONS: Record<string, string> = {
  no_pricing: "no pricing",
  no_route: "no route",
  no_usage: "no usage",
  // The turn produced a picture or a spoken answer the offering does not
  // price. Its token half is priced, and showing that half alone would read
  // as the bill, so the whole cost is withheld and named here instead.
  media_unpriced: "media unpriced",
};

type UsageSearch = {
  model?: string;
  provider?: string;
  key?: string;
  // request narrows the listing to the one record a request left. The
  // audit log links here with it.
  request?: string;
  status?: string;
  // guardrail keeps only the turns a guardrail refused or redacted.
  guardrail?: string;
  range?: string;
  selected?: string;
};

export const Route = createFileRoute("/usage")({
  component: UsagePage,
  validateSearch: (search: Record<string, unknown>): UsageSearch => {
    const str = (value: unknown) =>
      typeof value === "string" && value !== "" ? value : undefined;
    const status = str(search.status);
    const guardrail = str(search.guardrail);
    return {
      model: str(search.model),
      provider: str(search.provider),
      key: str(search.key),
      request: str(search.request),
      status: status && (STATUSES as readonly string[]).includes(status) ? status : undefined,
      guardrail:
        guardrail && (GUARDRAIL_VERDICTS as readonly string[]).includes(guardrail)
          ? guardrail
          : undefined,
      range: rangeOf(search.range),
      selected: str(search.selected),
    };
  },
});

// --- Scope: admin keys read the cross-key listing, other keys fall back
// to their own activity, and the page reports the distinction. One probe
// answers for the session; a locked own listing surfaces as the activity
// query's own error.

function useActivityScope(enabled: boolean) {
  return useQuery({ ...queries.activityScope(), enabled });
}

// --- Cells ---

// humanize turns a recorded wire name (provider_timeout) into words.
function humanize(value: string): string {
  return value.replaceAll("_", " ");
}

// StatusPill names the outcome a reader scans for. The two enforcement
// rejections get their own words; any other failure reads "error", and its
// class is the detail, in the title here and on its own row in the sheet.
function StatusPill({ record }: { record: ActivityRecord }) {
  const status = record.status;
  const code = record.status_code ? `HTTP ${record.status_code}` : undefined;
  if (status === "ok") {
    return (
      <Pill tone="success" title={code}>
        ok
      </Pill>
    );
  }
  if (status === "error") {
    let label = "error";
    if (record.status_code === 402) label = "budget exhausted";
    if (record.status_code === 429) label = "rate limited";
    const detail = [record.error_class && humanize(record.error_class), code]
      .filter(Boolean)
      .join(" · ");
    return (
      <Pill tone="error" title={detail ? `${label}: ${detail}` : label}>
        {label}
      </Pill>
    );
  }
  if (!status) return <span className="text-text-3">—</span>;
  return (
    <Pill tone="neutral" title={code}>
      {status}
    </Pill>
  );
}

function costReason(record: ActivityRecord): string | undefined {
  const reason = record.cost_unavailable_reason;
  if (!reason) return undefined;
  return COST_REASONS[reason] ?? humanize(reason);
}

function CostCell({ record }: { record: ActivityRecord }) {
  if (record.cost) {
    return (
      <span className="font-mono text-xs tabular-nums text-text-2">
        {formatNanoUSD(record.cost.nano_usd)}
      </span>
    );
  }
  const reason = costReason(record);
  if (!reason) return <span className="text-text-3">—</span>;
  // The pill can run out of column, so the title carries the whole reason.
  return (
    <Pill tone="warning" title={`Cost unavailable: ${reason}`}>
      {reason}
    </Pill>
  );
}

// CacheCell names the layer that answered: an exact replay reads "hit", and
// a semantic hit reads "semantic" with its similarity one hover away, so a
// reader separates a near-duplicate answer from a verbatim one.
function CacheCell({ record }: { record: ActivityRecord }) {
  const status = record.cache_status;
  if (status === "HIT") {
    const semantic = record.cache_semantic || (record.cache_similarity ?? 0) > 0;
    const similarity = record.cache_similarity ? formatSimilarity(record.cache_similarity) : undefined;
    return (
      <Pill
        tone="info"
        title={similarity ? `semantic hit · similarity ${similarity}` : "exact hit"}
      >
        {semantic ? "semantic" : "hit"}
      </Pill>
    );
  }
  return <span className="text-xs text-text-3">{status ? status.toLowerCase() : "—"}</span>;
}

function formatSimilarity(similarity: number): string {
  return similarity.toFixed(2);
}

// GuardrailCell reports how a guardrail closed the turn. A refusal is a
// failed request from the caller's side, so it wears the error tone; a
// redaction answered, so it wears the warning tone. An allowed turn reads
// as the quiet default.
function GuardrailCell({ record }: { record: ActivityRecord }) {
  const verdict = record.guardrail_verdict;
  const title = record.guardrail_check ? `check: ${record.guardrail_check}` : undefined;
  if (verdict === "refuse") {
    return (
      <Pill tone="error" title={title ?? "refused"}>
        refused
      </Pill>
    );
  }
  if (verdict === "redact") {
    return (
      <Pill tone="warning" title={title ?? "redacted"}>
        redacted
      </Pill>
    );
  }
  return <span className="text-xs text-text-3" title={title}>{verdict ? verdict : "—"}</span>;
}

// resolutionDiffers says whether the routed model is worth a second line.
// Routing often only prefixes the provider (groq/compound-mini →
// groq/groq/compound-mini); repeating that under every row reads as a
// different model when it is the same one.
function resolutionDiffers(record: ActivityRecord): boolean {
  const used = record.model_used;
  const requested = record.model_requested;
  if (!used || !requested || used === requested) return false;
  if (used === `${record.provider}/${requested}`) return false;
  if (used.endsWith(`/${requested}`)) return false;
  return true;
}

// Usage rows show absolute times when a range filter is active
// (DESIGN.md); the all-time view falls back to relative times.
function rowTime(record: ActivityRecord, rangeSeconds: number | undefined): React.ReactNode {
  if (!rangeSeconds) return <RelativeTime iso={record.timestamp} />;
  const at = new Date(record.timestamp);
  if (Number.isNaN(at.getTime())) return "—";
  if (rangeSeconds <= 86400) {
    return at.toLocaleTimeString("en-US", {
      hour12: false,
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
  }
  return `${at.toLocaleDateString("en-US", { month: "numeric", day: "numeric" })} ${at.toLocaleTimeString("en-US", { hour12: false, hour: "2-digit", minute: "2-digit" })}`;
}

// --- Table ---

// UsageTableMeta is what a cell needs from the page. It travels through
// table.options.meta so the columns stay module-level.
type UsageTableMeta = {
  // rangeSeconds picks absolute or relative row times (see rowTime).
  rangeSeconds: number | undefined;
};

declare module "@tanstack/react-table" {
  interface TableMeta<in out TFeatures extends TableFeatures, in out TData extends RowData> {
    usage?: UsageTableMeta;
  }
}

const usageColumns = dataColumns<ActivityRecord>();
const NUMBER = "font-mono text-xs tabular-nums text-text-2";

// Every column is a display column, so none sorts. The gateway pages the
// listing newest first, and a client sort would reorder only the pages
// already loaded while it reads as an order over the whole window.
//
// A narrow table drops whole priority tiers, highest first (DESIGN.md dense
// tables). Time and model always show; status goes last, then cost,
// latency, and overhead. The detail sheet a row opens shows every column a
// tier dropped. Each cell holds one line, because a virtual row has a fixed
// height: the routed model is in the title and the sheet.
const TIME = usageColumns.display({
  id: "time",
  header: "Time",
  size: 104,
  minSize: 96,
  meta: { className: "font-mono text-xs tabular-nums text-text-3 whitespace-nowrap" },
  cell: ({ row, table }) => {
    const rangeSeconds = table.options.meta?.usage?.rangeSeconds;
    return (
      <span title={rangeSeconds ? row.original.timestamp : undefined}>
        {rowTime(row.original, rangeSeconds)}
      </span>
    );
  },
});

const MODEL = usageColumns.display({
  id: "model",
  header: "Model",
  size: 200,
  minSize: 160,
  meta: { flex: true, className: "text-text-1" },
  cell: ({ row }) => {
    const record = row.original;
    if (!record.model_requested) return <span className="text-text-3">—</span>;
    return (
      <span className="flex min-w-0 items-center gap-1.5">
        <span className="truncate" title={record.model_requested}>
          {record.model_requested}
        </span>
        {resolutionDiffers(record) && (
          <span
            className="shrink-0 text-xs text-text-3"
            title={`Routed to ${record.model_used}`}
          >
            <span aria-hidden="true">↪</span>
            <span className="sr-only">routed to {record.model_used}</span>
          </span>
        )}
      </span>
    );
  },
});

const KEY = usageColumns.display({
  id: "key",
  header: "Key",
  size: 136,
  minSize: 112,
  meta: { priority: 4, className: "text-xs text-text-3" },
  cell: ({ row }) =>
    row.original.key_id ? <MiddleTruncate value={row.original.key_id} /> : "—",
});

const PROVIDER = usageColumns.display({
  id: "provider",
  header: "Provider",
  size: 112,
  minSize: 96,
  meta: { priority: 3, className: "truncate text-text-2" },
  cell: ({ row }) => row.original.provider ?? <span className="text-text-3">—</span>,
});

const STATUS = usageColumns.display({
  id: "status",
  header: "Status",
  size: 148,
  minSize: 120,
  meta: { priority: 1 },
  cell: ({ row }) => <StatusPill record={row.original} />,
});

const TOKENS = usageColumns.display({
  id: "tokens",
  header: "Tokens",
  size: 88,
  minSize: 80,
  meta: { priority: 3, align: "end", className: NUMBER },
  cell: ({ row }) => (row.original.tokens?.total ? formatCount(row.original.tokens.total) : "—"),
});

const OVERHEAD = usageColumns.display({
  id: "overhead",
  header: () => (
    <span title={`Partial: ${TIMING_BOUNDARY[GATEWAY_ADDED]?.sentence ?? ""}`}>Overhead</span>
  ),
  size: 88,
  minSize: 80,
  meta: { priority: 2, align: "end", className: NUMBER },
  cell: ({ row }) =>
    row.original.overhead_ms !== undefined ? formatMs(row.original.overhead_ms) : "—",
});

const TTFT = usageColumns.display({
  id: "ttft",
  header: () => (
    <span title="Partial: from the start of the gateway service to the first stream event (streamed requests)">
      TTFT
    </span>
  ),
  size: 80,
  minSize: 72,
  meta: { priority: 5, align: "end", className: NUMBER },
  cell: ({ row }) =>
    row.original.streaming && row.original.ttft_ms !== undefined
      ? formatMs(row.original.ttft_ms)
      : "—",
});

const LATENCY = usageColumns.display({
  id: "latency",
  header: () => <span title={`Partial: ${RECORD_TIMING.sentence}`}>Latency</span>,
  size: 88,
  minSize: 80,
  meta: { priority: 2, align: "end", className: NUMBER },
  cell: ({ row }) => formatMs(row.original.latency_ms),
});

const COST = usageColumns.display({
  id: "cost",
  header: "Cost",
  size: 120,
  minSize: 96,
  meta: { priority: 2, align: "end" },
  cell: ({ row }) => <CostCell record={row.original} />,
});

const CACHE = usageColumns.display({
  id: "cache",
  header: "Cache",
  size: 96,
  minSize: 88,
  meta: { priority: 5 },
  cell: ({ row }) => <CacheCell record={row.original} />,
});

const GUARDRAIL = usageColumns.display({
  id: "guardrail",
  header: () => <span title="How a guardrail closed the turn">Guardrail</span>,
  size: 104,
  minSize: 96,
  meta: { priority: 6 },
  cell: ({ row }) => <GuardrailCell record={row.original} />,
});

// An admin key reads every key's traffic, so its table adds the key column.
const ADMIN_COLUMNS = usageColumns.columns([
  TIME, MODEL, KEY, PROVIDER, STATUS, TOKENS, OVERHEAD, TTFT, LATENCY, COST, CACHE, GUARDRAIL,
]);
const OWN_COLUMNS = usageColumns.columns([
  TIME, MODEL, PROVIDER, STATUS, TOKENS, OVERHEAD, TTFT, LATENCY, COST, CACHE, GUARDRAIL,
]);

// --- Charts ---

type EdgeTickProps = {
  x?: number | string;
  y?: number | string;
  payload?: { value?: string | number; coordinate?: number };
  index?: number;
  visibleTicksCount?: number;
};

// EdgeTick draws a time label on the x axis. The first and last labels sit
// on the plot edges, where a centered label spills half its width past the
// chart and is cut. Recharts moves such a label inward by its own measure
// of the text, which misses the mono face. These two anchor at their point
// instead, the first by its start and the last by its end; the others
// center where Recharts put them.
function EdgeTick({ x, y, payload, index = 0, visibleTicksCount = 0 }: EdgeTickProps) {
  const first = index === 0;
  const last = index === visibleTicksCount - 1;
  const edge = (first || last) && payload?.coordinate !== undefined;
  return (
    <text
      x={edge ? payload?.coordinate : x}
      y={y}
      dy="0.71em"
      textAnchor={first ? "start" : last ? "end" : "middle"}
      {...AXIS_TICK}
    >
      {payload?.value}
    </text>
  );
}

// --- Detail panel ---

// RECORD_TIMING labels the timings of one usage record. The gateway measures
// them inside the proxy service, so they are partial.
const RECORD_TIMING = timingLabel({ boundary: GATEWAY_SERVICE, complete: false });

function DetailRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-4 border-b border-border-1 py-2 text-sm last:border-b-0">
      <dt className="shrink-0 text-text-3">{label}</dt>
      <dd className="min-w-0 text-right text-text-1">{children}</dd>
    </div>
  );
}

function CopyableId({ value, subject }: { value: string | undefined; subject: string }) {
  if (!value) return <span className="text-text-3">—</span>;
  return (
    <span className="flex items-start justify-end gap-1">
      <code className="break-all font-mono text-xs text-text-2">{value}</code>
      <CopyButton text={value} subject={subject} className="-my-1" />
    </span>
  );
}

function RequestDetail({
  record,
  admin,
  onClose,
}: {
  record: ActivityRecord;
  admin: boolean;
  onClose: () => void;
}) {
  // Display names come from the shared provider-catalog query; react-query
  // dedupes this against the Providers page fetch.
  const catalog = useQuery({
    ...queries.providerCatalog(),
  });
  const providerName = catalog.data?.find(
    (entry) => entry.id === record.provider,
  )?.name;
  const tokens = record.tokens ?? {};
  const tokenParts = (
    [
      ["input", tokens.input],
      ["output", tokens.output],
      ["total", tokens.total],
      ["reasoning", tokens.reasoning],
      ["cache read", tokens.cache_read],
      ["cache write", tokens.cache_write],
      ["audio in", tokens.audio_input],
      ["audio out", tokens.audio_output],
    ] as const
  ).filter(([, count]) => count);
  const mediaParts = (
    [["images", record.media?.generated_images]] as const
  ).filter(([, count]) => count);
  const at = record.timestamp ? new Date(record.timestamp) : null;
  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <SheetContent>
        <SheetHeader>
          <SheetTitle>{record.model_requested ?? "Request"}</SheetTitle>
        </SheetHeader>
        <SheetBody>
          <dl>
            {/* The table cuts IDs head…tail to fit a row. The sheet shows
                each one whole, beside the control that copies it. */}
            <DetailRow label="Request">
              <CopyableId value={record.request_id} subject="request ID" />
            </DetailRow>
            {admin && (
              <DetailRow label="Key">
                <CopyableId value={record.key_id} subject="key ID" />
              </DetailRow>
            )}
            <DetailRow label="Time">
              <span title={record.timestamp}>
                {at && !Number.isNaN(at.getTime()) ? at.toLocaleString() : "—"}
              </span>
            </DetailRow>
            {record.protocol && <DetailRow label="Protocol">{record.protocol}</DetailRow>}
            {record.operation && (
              <DetailRow label="Operation">
                {record.operation}
                {record.streaming ? " (streaming)" : ""}
              </DetailRow>
            )}
            {record.model_requested && (
              <DetailRow label="Model requested">
                <CopyableId value={record.model_requested} subject="model requested" />
              </DetailRow>
            )}
            {resolutionDiffers(record) && (
              <DetailRow label="Model used">
                <CopyableId value={record.model_used} subject="model used" />
              </DetailRow>
            )}
            <DetailRow label="Provider">
              {record.provider ? providerLabel(record.provider, providerName) : "unrouted"}
            </DetailRow>
            <DetailRow label="Status">
              <StatusPill record={record} />
            </DetailRow>
            {record.error_class && (
              <DetailRow label="Error class">{humanize(record.error_class)}</DetailRow>
            )}
            {record.attempts ? <DetailRow label="Attempts">{record.attempts}</DetailRow> : null}
            {Number.isFinite(record.routing_ms) && record.routing_ms ? (
              <DetailRow label="Routing">{formatMs(record.routing_ms)}</DetailRow>
            ) : null}
            <DetailRow label="Gateway latency">{formatMs(record.latency_ms)}</DetailRow>
            {record.overhead_ms !== undefined && (
              <DetailRow label="Starport overhead">{formatMs(record.overhead_ms)}</DetailRow>
            )}
            {record.streaming && record.ttft_ms !== undefined && (
              <DetailRow label="TTFT">{formatMs(record.ttft_ms)}</DetailRow>
            )}
            <DetailRow label="Timing">
              <span title={RECORD_TIMING.sentence}>{RECORD_TIMING.text}</span>
            </DetailRow>
            {record.cache_status && (
              <DetailRow label="Cache">
                <CacheCell record={record} />
                {record.cache_similarity ? (
                  <span className="ml-2 font-mono text-xs tabular-nums text-text-3">
                    {formatSimilarity(record.cache_similarity)} similar
                  </span>
                ) : null}
              </DetailRow>
            )}
            {record.guardrail_verdict && (
              <DetailRow label="Guardrail">
                <GuardrailCell record={record} />
                {record.guardrail_check ? (
                  <span className="ml-2 font-mono text-xs text-text-3">{record.guardrail_check}</span>
                ) : null}
              </DetailRow>
            )}
            <DetailRow label="Cost">
              {record.cost ? (
                <span className="tabular-nums">
                  {formatNanoUSD(record.cost.nano_usd)} {record.cost.currency ?? "USD"}
                </span>
              ) : (
                <span className="text-warning">
                  unavailable — {costReason(record) ?? "unknown"}
                </span>
              )}
            </DetailRow>
            <DetailRow label="Tokens">
              {tokenParts.length ? (
                <span className="tabular-nums">
                  {tokenParts.map(([name, count]) => `${name} ${formatCount(count)}`).join(" · ")}
                  {record.tokens_estimated ? " (estimated)" : ""}
                </span>
              ) : (
                "—"
              )}
            </DetailRow>
            {mediaParts.length > 0 && (
              <DetailRow label="Media">
                <span className="tabular-nums">
                  {mediaParts.map(([name, count]) => `${name} ${formatCount(count)}`).join(" · ")}
                </span>
              </DetailRow>
            )}
          </dl>
        </SheetBody>
      </SheetContent>
    </Sheet>
  );
}

// --- Page ---

function Header() {
  return (
    <PageHeader
      title="Usage"
      description="Every request through the gateway: models, providers, tokens, latency, gateway overhead, and cost."
    />
  );
}

function UsagePage() {
  const keyUsable = useGatewayAccess();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const scope = useActivityScope(keyUsable);
  const admin = scope.data === "admin";

  const range = search.range ?? "24h";
  const rangeSeconds = RANGE_SECONDS[range];

  const setSearch = (patch: Partial<UsageSearch>) => {
    void navigate({
      search: (previous: UsageSearch) => ({ ...previous, ...patch }),
      replace: true,
    });
  };

  // Text filters debounce into the URL so the server-side query refires
  // once per pause, not per keystroke.
  const [modelDraft, setModelDraft] = useState(search.model ?? "");
  const [providerDraft, setProviderDraft] = useState(search.provider ?? "");
  const [keyDraft, setKeyDraft] = useState(search.key ?? "");
  const [requestDraft, setRequestDraft] = useState(search.request ?? "");
  useEffect(() => {
    const timer = setTimeout(() => {
      void navigate({
        search: (previous: UsageSearch) => ({
          ...previous,
          model: modelDraft.trim() || undefined,
          provider: providerDraft.trim() || undefined,
          key: keyDraft.trim() || undefined,
          request: requestDraft.trim() || undefined,
        }),
        replace: true,
      });
    }, 300);
    return () => clearTimeout(timer);
  }, [modelDraft, providerDraft, keyDraft, requestDraft, navigate]);

  const modelRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "/" || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      event.preventDefault();
      modelRef.current?.focus();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  // The since bound is pinned per window selection; refetching with the
  // same key reuses it, changing any filter recomputes it.
  const sinceISO = useMemo(
    () => (rangeSeconds ? new Date(Date.now() - rangeSeconds * 1000).toISOString() : undefined),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      rangeSeconds,
      search.model,
      search.provider,
      search.status,
      search.guardrail,
      search.key,
      search.request,
    ],
  );

  const filters: ActivityFilters = {
    model: search.model,
    provider: search.provider,
    status: search.status,
    guardrail: search.guardrail,
    key_id: admin ? search.key : undefined,
    request_id: search.request,
    limit: PAGE_LIMIT,
  };

  const activity = useInfiniteQuery({
    ...queries.activity({
      scope: scope.data ?? "own",
      filters,
      sinceISO,
    }),
    enabled: scope.data === "admin" || scope.data === "own",
    // A filter change keeps the rows on screen until the new page lands.
    placeholderData: keepPreviousData,
  });
  // readError is the first failed read on the page's path. The listing
  // waits on the scope probe, so a probe that fails leaves the listing
  // pending forever: the probe error must reach the page itself. A read
  // that is still retrying reports its last failure, not a skeleton.
  const readError =
    activity.error ??
    (activity.failureCount > 0 ? activity.failureReason : null) ??
    scope.error ??
    (scope.failureCount > 0 ? scope.failureReason : null);
  const locked = readError instanceof ApiError && readError.needsKey;
  const unconfigured =
    scope.data === "unconfigured" ||
    (readError instanceof ApiError && readError.status === 503);
  // A refetch ignores `enabled`, so while the scope is unknown the retry
  // asks the probe alone. The listing starts when the probe answers.
  const retry = () => {
    if (scope.data === undefined) void scope.refetch();
    else void activity.refetch();
  };

  // Eagerly page in up to AUTO_PAGES so charts cover the window. Placeholder
  // pages belong to the previous filter, so they never page further.
  const pageCount = activity.data?.pages.length ?? 0;
  useEffect(() => {
    if (!activity.hasNextPage || activity.isFetchingNextPage || activity.isPlaceholderData) {
      return;
    }
    if (pageCount >= AUTO_PAGES) return;
    void activity.fetchNextPage();
  }, [
    activity.hasNextPage,
    activity.isFetchingNextPage,
    activity.isPlaceholderData,
    activity.fetchNextPage,
    pageCount,
  ]);

  const records = useMemo(
    () => activity.data?.pages.flatMap((page) => page.data ?? []) ?? [],
    [activity.data],
  );
  const partial = Boolean(activity.hasNextPage);
  const suffix = partial ? "+" : "";

  // The open request lives in the address. A record without a request id
  // falls back to its timestamp, which every record carries.
  const recordKey = (record: ActivityRecord) => record.request_id ?? record.timestamp;
  const selected = search.selected
    ? (records.find((record) => recordKey(record) === search.selected) ?? null)
    : null;
  const setSelected = (record: ActivityRecord | null) =>
    setSearch({ selected: record ? recordKey(record) : undefined });

  // A sample that still has pages behind it is the newest slice of the
  // window, so the charts cover only what loaded and the caption says so.
  const series = useMemo(
    () => bucketize(records, rangeSeconds, { truncated: partial }),
    [records, rangeSeconds, partial],
  );
  const buckets = series.buckets;
  const caption = describeBuckets(series, records.length);
  const animate = useChartMotion();
  const requestsEnd = endpointOf(buckets, requestsOf, CHART.neutral);
  const tokensEnd = endpointOf(buckets, (bucket) => bucket.tokens, CHART.neutral);
  const spendEnd = endpointOf(buckets, (bucket) => bucket.spendNano, CHART.neutral);
  const latencyEnd = endpointOf(buckets, (bucket) => bucket.latency, CHART.neutral);

  // Each value axis owns its ticks, so no two labels read the same and the
  // axis is as wide as its longest label. The requests peak is the stack.
  const axes = useMemo(() => {
    const peak = (value: (bucket: Bucket) => number | null) =>
      Math.max(0, ...buckets.map((bucket) => value(bucket) ?? 0));
    return {
      requests: niceAxis(peak(requestsOf), "count"),
      tokens: niceAxis(peak((bucket) => bucket.tokens), "count"),
      spend: niceAxis(peak((bucket) => bucket.spendNano), "nanoUSD"),
      latency: niceAxis(peak((bucket) => bucket.latency), "ms"),
    };
  }, [buckets]);

  const totals = useMemo(() => {
    let tokens = 0;
    let spendNano = 0;
    let priced = 0;
    let withoutCost = 0;
    let errors = 0;
    let semantic = 0;
    let latencyTotal = 0;
    let latencyCount = 0;
    for (const record of records) {
      if (record.cache_semantic || (record.cache_similarity ?? 0) > 0) semantic++;
      tokens += record.tokens?.total ?? 0;
      if (record.cost) {
        spendNano += record.cost.nano_usd ?? 0;
        priced++;
      } else {
        withoutCost++;
      }
      if (record.status === "error") errors++;
      if (Number.isFinite(record.latency_ms)) {
        latencyTotal += record.latency_ms ?? 0;
        latencyCount++;
      }
    }
    return {
      tokens,
      spendNano,
      priced,
      withoutCost,
      errors,
      semantic,
      avgLatency: latencyCount ? latencyTotal / latencyCount : undefined,
    };
  }, [records]);

  // The export streams the rows the listing shows, under the same filters
  // and window, as a file the browser saves. The page fetches the bytes
  // itself because a bearer key never rides a plain link.
  const [exporting, setExporting] = useState<ActivityExportFormat | null>(null);
  const [exportError, setExportError] = useState<string | null>(null);
  const exportRows = async (format: ActivityExportFormat) => {
    setExporting(format);
    setExportError(null);
    try {
      const blob = await exportActivity(scope.data === "admin" ? "admin" : "own", { ...filters, since: sinceISO }, format);
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = `starport-activity-${range}.${format}`;
      document.body.appendChild(anchor);
      anchor.click();
      anchor.remove();
      URL.revokeObjectURL(url);
    } catch (error) {
      setExportError(error instanceof Error ? error.message : String(error));
    } finally {
      setExporting(null);
    }
  };

  if (locked) {
    return (
      <div className="flex flex-col gap-4">
        <Header />
        <p className="text-base text-text-3">
          Usage needs a key with the activity scope. Update it in Settings.
        </p>
      </div>
    );
  }

  if (unconfigured) {
    return (
      <div className="flex flex-col gap-4">
        <Header />
        <p className="text-base text-text-3">
          Usage accounting is not configured on this gateway.
        </p>
      </div>
    );
  }

  const hasFilters = Boolean(
    search.model ||
      search.provider ||
      search.status ||
      search.guardrail ||
      search.key ||
      search.request,
  );
  const loading = !readError && (scope.isPending || activity.isPending);
  const tableMeta = { usage: { rangeSeconds } };

  return (
    <div className="flex flex-col gap-4">
      <Header />

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative max-sm:w-full">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-text-3" />
          <input
            ref={modelRef}
            type="search"
            placeholder="Filter by model  /"
            aria-label="Filter by model"
            value={modelDraft}
            onChange={(event) => setModelDraft(event.target.value)}
            className={cn(INPUT_CLASS, "w-56 pl-8 max-sm:w-full")}
          />
        </div>
        <input
          type="search"
          placeholder="Filter by provider"
          aria-label="Filter by provider"
          value={providerDraft}
          onChange={(event) => setProviderDraft(event.target.value)}
          className={cn(INPUT_CLASS, "w-40 max-sm:w-full")}
        />
        {admin && (
          <input
            type="search"
            placeholder="Filter by key ID"
            aria-label="Filter by key ID"
            value={keyDraft}
            onChange={(event) => setKeyDraft(event.target.value)}
            className={cn(INPUT_CLASS, "w-40 font-mono placeholder:font-sans max-sm:w-full")}
          />
        )}
        <input
          type="search"
          placeholder="Filter by request ID"
          aria-label="Filter by request ID"
          value={requestDraft}
          onChange={(event) => setRequestDraft(event.target.value)}
          className={cn(INPUT_CLASS, "w-44 font-mono placeholder:font-sans max-sm:w-full")}
        />
        <Select
          aria-label="Filter by status"
          value={search.guardrail ? `${GUARDRAIL_OPTION}${search.guardrail}` : (search.status ?? "")}
          onChange={(event) => {
            const value = event.target.value;
            if (value.startsWith(GUARDRAIL_OPTION)) {
              setSearch({ status: undefined, guardrail: value.slice(GUARDRAIL_OPTION.length) });
            } else {
              setSearch({ status: value || undefined, guardrail: undefined });
            }
          }}
        >
          <option value="">Any status</option>
          {STATUSES.map((status) => (
            <option key={status} value={status}>
              {status}
            </option>
          ))}
          <optgroup label="Guardrail">
            {GUARDRAIL_VERDICTS.map((verdict) => (
              <option key={verdict} value={`${GUARDRAIL_OPTION}${verdict}`}>
                {GUARDRAIL_LABELS[verdict]}
              </option>
            ))}
          </optgroup>
        </Select>
        <Select
          aria-label="Time range"
          value={range}
          onChange={(event) =>
            setSearch({ range: event.target.value === "24h" ? undefined : event.target.value })
          }
        >
          {Object.entries(RANGE_LABELS).map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </Select>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {/* With no listing there is no count: a failed read is not zero rows. */}
          {(loading || activity.data) && (
            <span className="text-xs tabular-nums text-text-3">
              {loading
                ? "loading…"
                : `${formatCount(records.length)}${suffix} requests · ${scope.data === "admin" ? "all keys" : "your key"}`}
            </span>
          )}
        <GhostButton
          disabled={exporting !== null || !activity.data}
          onClick={() => void exportRows("ndjson")}
          title="Download the filtered rows as NDJSON, one JSON record per line"
        >
          <Download className="size-3.5" aria-hidden="true" />
          {exporting === "ndjson" ? "Exporting…" : "Export NDJSON"}
        </GhostButton>
        <GhostButton
          disabled={exporting !== null || !activity.data}
          onClick={() => void exportRows("csv")}
          title="Download the filtered rows as CSV"
        >
          <Download className="size-3.5" aria-hidden="true" />
          {exporting === "csv" ? "Exporting…" : "Export CSV"}
        </GhostButton>
        </div>
      </div>
      {exportError && (
        <p role="alert" className="text-xs text-error">
          Export failed: {exportError}
        </p>
      )}

      {readError && !activity.data ? (
        <QueryError what="usage" error={readError} onRetry={retry} />
      ) : loading ? (
        <TableSkeleton columns={6} rows={8} />
      ) : records.length === 0 ? (
        <Empty
          icon={BarChart3}
          snippet={
            hasFilters
              ? undefined
              : `curl ${window.location.origin}/v1/chat/completions \\
  -H "Authorization: Bearer $STARPORT_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{"model":"<model id from /models>","messages":[{"role":"user","content":"hello"}]}'`
          }
        >
          {hasFilters
            ? "No requests match these filters."
            : "No traffic in this window yet. Send a request through the gateway:"}
        </Empty>
      ) : (
        <>
          <div className="grid grid-cols-1 gap-3 @2xl:grid-cols-2 @5xl:grid-cols-4">
            <ChartCard
              title="Requests"
              value={
                <>
                  {formatCount(records.length)}
                  {suffix}
                  {totals.errors > 0 && (
                    <>
                      <span className="mx-1.5 font-normal text-text-3">·</span>
                      <span className="text-error">
                        {formatCount(totals.errors)} errors
                      </span>
                    </>
                  )}
                  {totals.semantic > 0 && (
                    <>
                      <span className="mx-1.5 font-normal text-text-3">·</span>
                      <span className="text-info" title="Answered by the semantic cache">
                        {formatCount(totals.semantic)} semantic
                      </span>
                    </>
                  )}
                </>
              }
              series={REQUEST_SERIES}
              caption={caption}
            >
              <BarChart
                data={buckets}
                syncId={USAGE_SYNC_ID}
                margin={{ top: 4, right: 12, bottom: 0, left: 0 }}
              >
                <CartesianGrid stroke={CHART.grid} vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={EdgeTick}
                  tickLine={false}
                  axisLine={false}
                  interval="preserveStartEnd"
                  minTickGap={32}
                />
                <YAxis
                  width={axes.requests.width}
                  domain={axes.requests.domain}
                  ticks={axes.requests.ticks}
                  interval={0}
                  tick={AXIS_TICK}
                  tickLine={false}
                  axisLine={false}
                  tickFormatter={axes.requests.format}
                />
                <Tooltip
                  cursor={{ fill: "var(--bg-hover)" }}
                  content={({ active, payload, label }) => (
                    <ChartTip
                      active={active}
                      label={titleOf(payload, label)}
                      rows={(payload ?? [])
                        .filter((item) => Number(item.value) > 0)
                        .map((item) => ({
                          name: String(item.name),
                          value: formatCount(Number(item.value)),
                          color: item.color as string | undefined,
                        }))}
                    />
                  )}
                />
                {REQUEST_SERIES.map((item) => (
                  <Bar
                    key={item.name}
                    dataKey={item.name}
                    stackId="req"
                    name={item.name}
                    fill={item.color}
                    fillOpacity={item.opacity}
                    isAnimationActive={animate}
                  />
                ))}
                {requestsEnd && <ReferenceDot {...requestsEnd} />}
              </BarChart>
            </ChartCard>

            <ChartCard
              title="Tokens"
              value={`${formatCount(totals.tokens)}${suffix}`}
              caption={caption}
            >
              <AreaChart
                data={buckets}
                syncId={USAGE_SYNC_ID}
                margin={{ top: 4, right: 12, bottom: 0, left: 0 }}
              >
                <CartesianGrid stroke={CHART.grid} vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={EdgeTick}
                  tickLine={false}
                  axisLine={false}
                  interval="preserveStartEnd"
                  minTickGap={32}
                />
                <YAxis
                  width={axes.tokens.width}
                  domain={axes.tokens.domain}
                  ticks={axes.tokens.ticks}
                  interval={0}
                  tick={AXIS_TICK}
                  tickLine={false}
                  axisLine={false}
                  tickFormatter={axes.tokens.format}
                />
                <Tooltip
                  cursor={CURSOR}
                  content={({ active, payload, label }) => (
                    <ChartTip
                      active={active}
                      label={titleOf(payload, label)}
                      rows={(payload ?? []).map((item) => ({
                        name: "tokens",
                        value: formatCount(Number(item.value)),
                      }))}
                    />
                  )}
                />
                <Area
                  dataKey="tokens"
                  stroke={CHART.neutral}
                  strokeWidth={1.5}
                  fill={CHART.neutral}
                  fillOpacity={0.12}
                  dot={false}
                  activeDot={{ r: 2.5, fill: CHART.neutral, stroke: "none" }}
                  isAnimationActive={animate}
                />
                {tokensEnd && <ReferenceDot {...tokensEnd} />}
              </AreaChart>
            </ChartCard>

            <ChartCard
              title="Spend"
              value={
                totals.priced ? (
                  <>
                    {formatNanoUSD(totals.spendNano)}
                    {suffix}
                    {totals.withoutCost > 0 && (
                      <span className="ml-2 font-normal text-text-3">
                        {formatCount(totals.withoutCost)} w/o cost
                      </span>
                    )}
                  </>
                ) : (
                  "—"
                )
              }
              caption={caption}
            >
              <AreaChart
                data={buckets}
                syncId={USAGE_SYNC_ID}
                margin={{ top: 4, right: 12, bottom: 0, left: 0 }}
              >
                <CartesianGrid stroke={CHART.grid} vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={EdgeTick}
                  tickLine={false}
                  axisLine={false}
                  interval="preserveStartEnd"
                  minTickGap={32}
                />
                <YAxis
                  width={axes.spend.width}
                  domain={axes.spend.domain}
                  ticks={axes.spend.ticks}
                  interval={0}
                  tick={AXIS_TICK}
                  tickLine={false}
                  axisLine={false}
                  tickFormatter={axes.spend.format}
                />
                <Tooltip
                  cursor={CURSOR}
                  content={({ active, payload, label }) => (
                    <ChartTip
                      active={active}
                      label={titleOf(payload, label)}
                      rows={(payload ?? []).map((item) => ({
                        name: "spend",
                        value: formatNanoUSD(Number(item.value)),
                      }))}
                    />
                  )}
                />
                <Area
                  dataKey="spendNano"
                  stroke={CHART.neutral}
                  strokeWidth={1.5}
                  fill={CHART.neutral}
                  fillOpacity={0.12}
                  dot={false}
                  activeDot={{ r: 2.5, fill: CHART.neutral, stroke: "none" }}
                  isAnimationActive={animate}
                />
                {spendEnd && <ReferenceDot {...spendEnd} />}
              </AreaChart>
            </ChartCard>

            <ChartCard
              title="Gateway latency"
              value={totals.avgLatency !== undefined ? `${formatMs(totals.avgLatency)} avg` : "—"}
              caption={caption}
            >
              <LineChart
                data={buckets}
                syncId={USAGE_SYNC_ID}
                margin={{ top: 4, right: 12, bottom: 0, left: 0 }}
              >
                <CartesianGrid stroke={CHART.grid} vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={EdgeTick}
                  tickLine={false}
                  axisLine={false}
                  interval="preserveStartEnd"
                  minTickGap={32}
                />
                <YAxis
                  width={axes.latency.width}
                  domain={axes.latency.domain}
                  ticks={axes.latency.ticks}
                  interval={0}
                  tick={AXIS_TICK}
                  tickLine={false}
                  axisLine={false}
                  tickFormatter={axes.latency.format}
                />
                <Tooltip
                  cursor={CURSOR}
                  content={({ active, payload, label }) => (
                    <ChartTip
                      active={active}
                      label={titleOf(payload, label)}
                      rows={(payload ?? [])
                        .filter((item) => item.value !== null && item.value !== undefined)
                        .map((item) => ({
                          name: "avg latency",
                          value: formatMs(Number(item.value)),
                        }))}
                    />
                  )}
                />
                <Line
                  dataKey="latency"
                  stroke={CHART.neutral}
                  strokeWidth={1.5}
                  dot={false}
                  activeDot={{ r: 2.5, fill: CHART.neutral, stroke: "none" }}
                  isAnimationActive={animate}
                />
                {latencyEnd && <ReferenceDot {...latencyEnd} />}
              </LineChart>
            </ChartCard>
          </div>

          {readError && (
            <QueryError what="usage" error={readError} onRetry={retry} variant="inline" />
          )}
          <DataTable
            aria-label="Usage"
            columns={admin ? ADMIN_COLUMNS : OWN_COLUMNS}
            data={records}
            meta={tableMeta}
            getRowId={(record, index) => `${recordKey(record)}-${index}`}
            onRowActivate={setSelected}
            rowTestId="usage-row"
          />
          <DataTableFooter
            loaded={records.length}
            unit={{ one: "request", other: "requests" }}
            bound={PAGE_LIMIT}
            hasMore={partial}
            loading={activity.isFetchingNextPage}
            onLoadMore={() => void activity.fetchNextPage()}
            loadLabel="Load older requests"
          />
        </>
      )}

      {selected && (
        <RequestDetail record={selected} admin={admin} onClose={() => setSelected(null)} />
      )}
    </div>
  );
}
