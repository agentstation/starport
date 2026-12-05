import { useQuery } from "@tanstack/react-query";
import { ScanText } from "lucide-react";
import type { ReactNode } from "react";

import {
  accessMessage,
  ApiError,
  RECOGNITION_OPERATION,
  type ActivityRecord,
  type Model,
} from "@/lib/api";
import { DOCUMENT_ACTIVITY_LIMIT, queries } from "@/lib/queries";
import {
  formatMs,
  formatNanoUSD,
} from "@/lib/format";
import { useGatewayAccess } from "@/lib/useGatewayAccess";

import { DataTableFooter } from "@/components/ui/DataTable";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Empty } from "@/components/ui/Empty";
import { TableSkeleton } from "@/components/ui/skeleton";
import { RelativeTime } from "@/components/ui/RelativeTime";
import { QueryError } from "@/components/ui/QueryError";

// Recognition charges use the provider's declared page or token units.

function perThousand(value: string | undefined): string | null {
  if (value === undefined || value.trim() === "") return null;
  const amount = Number(value) * 1000;
  return Number.isFinite(amount) && amount >= 0
    ? amount.toLocaleString("en-US", { maximumFractionDigits: 9 }) : null;
}

// extractions keeps the turns that attached a document. The engine name is the
// marker: the gateway writes it only when it read something, so a record
// without one is an ordinary chat turn rather than a document turn of no pages.
function extractions(records: ActivityRecord[]): ActivityRecord[] {
  return records.filter((record) => Boolean(record.parser_engine));
}

// pageReading describes one turn's document read in the terms a reader asks
// about: which engine, how many pages, and what it cost.
type pageReading = {
  cached: boolean;
  pages: number;
  detail: string;
};

// readingOf derives the page breakdown from the counts the record carries. The
// engine name is never consulted, because the gateway may add engines this
// console has not heard of and the counts stay true for all of them.
function readingOf(record: ActivityRecord): pageReading {
  const pages = record.document_pages ?? 0;
  const recognized = record.recognized_pages ?? 0;
  const native = record.native_pages ?? 0;
  const parts: string[] = [];
  if (recognized) parts.push(`${recognized} recognized`);
  if (native) parts.push(`${native} read in process`);
  return {
    cached: record.extraction_cached === true,
    pages,
    detail: parts.join(" · "),
  };
}

// Recognition offerings report actual billing units and optional input estimates.
type recognitionOffering = {
  model: string;
  provider: string;
  providerModelID: string;
  basis?: string;
  prompt?: string;
  completion?: string;
  estimate?: { tokens: number; source: string; assumptions: string };
  pagePrice?: string;
  currency?: string;
};

function recognitionOfferings(models: Model[]): recognitionOffering[] {
  const offerings: recognitionOffering[] = [];
  for (const model of models) {
    for (const offering of model.offerings ?? []) {
      if (!(offering.operations ?? []).includes(RECOGNITION_OPERATION)) continue;
      offerings.push({
        model: model.id,
        provider: offering.provider,
        providerModelID: offering.provider_model_id,
        basis: offering.billing?.recognition?.basis,
        prompt: offering.pricing?.prompt,
        completion: offering.pricing?.completion,
        estimate: offering.billing?.recognition?.input_page_estimate,
        pagePrice: offering.pricing?.page_input,
        currency: offering.pricing?.currency,
      });
    }
  }
  return offerings;
}

// CostCell answers the one question the console exists to answer here: what
// this document read cost. The four answers are unlike each other, and a cell
// that showed a bare zero for three of them would tell a reader a paid page
// was free.
function CostCell({ record }: { record: ActivityRecord }) {
  const reading = readingOf(record);
  if (reading.cached) {
    return (
      <span data-testid="document-cached" className="text-success">
        cached — no charge
      </span>
    );
  }
  if (record.extraction_cost) {
    return (
      <span className="tabular-nums text-text-2">
        {formatNanoUSD(record.extraction_cost.nano_usd)}{" "}
        {record.extraction_cost.currency ?? "USD"}
      </span>
    );
  }
  if (record.recognized_pages || record.extractions?.length) {
    return (
      <span className="text-warning">
        unpriced — {record.extractions?.find((entry) => !entry.cost)?.cost_unavailable_reason ?? record.cost_unavailable_reason ?? "unknown"}
      </span>
    );
  }
  return <span className="text-text-3">free — read in process</span>;
}

function ExtractionRows({ records }: { records: ActivityRecord[] }) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>When</TableHead>
          <TableHead>Model</TableHead>
          <TableHead>Engine</TableHead>
          <TableHead numeric>Pages</TableHead>
          <TableHead numeric>Took</TableHead>
          <TableHead>Cost</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {records.map((record) => {
          const reading = readingOf(record);
          return (
            <TableRow key={record.request_id ?? record.timestamp} data-testid="document-row">
              <TableCell kind="meta">
                <RelativeTime iso={record.timestamp} />
              </TableCell>
              <TableCell kind="code">
                {record.model_used ?? record.model_requested ?? "—"}
              </TableCell>
              <TableCell kind="meta" tone="secondary" data-testid="document-engine">
                {record.parser_engine}
              </TableCell>
              <TableCell numeric data-testid="document-pages">
                {reading.pages}
                {reading.detail && (
                  <span className="ml-2 text-xs text-text-3">
                    {reading.detail}
                  </span>
                )}
              </TableCell>
              <TableCell kind="meta" numeric>
                {formatMs(record.extraction_millis)}
              </TableCell>
              <TableCell kind="meta" data-testid="document-cost">
                <CostCell record={record} />
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}

function RecognitionPrices({ offerings }: { offerings: recognitionOffering[] }) {
  if (offerings.length === 0) {
    return (
      <p data-testid="recognition-models" className="text-sm text-text-3">
        No provider in this catalog reads documents. Every attachment reaches
        the engine that runs inside this gateway.
      </p>
    );
  }
  return (
    <Table data-testid="recognition-models">
      <TableHeader>
        <TableRow>
          <TableHead>Model</TableHead>
          <TableHead>Provider</TableHead>
          <TableHead>Provider model</TableHead>
          <TableHead numeric>Billing</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {offerings.map((offering) => (
          <TableRow
            key={`${offering.provider}/${offering.providerModelID}`}
            data-testid="recognition-row"
          >
            <TableCell kind="code">
              {offering.model}
            </TableCell>
            <TableCell>{offering.provider}</TableCell>
            <TableCell kind="code" tone="muted">
              {offering.providerModelID}
            </TableCell>
            <TableCell kind="code" numeric>
              {offering.basis === "pages" && perThousand(offering.pagePrice) !== null ? (
                `${perThousand(offering.pagePrice)} ${offering.currency ?? "unknown currency"} / 1K pages`
              ) : offering.basis === "tokens" ? (
                <>
                  <div>Token billing · {offering.currency ?? "unknown currency"}</div>
                  <div>Input: {perThousand(offering.prompt) ?? "unknown"} / 1K tokens</div>
                  <div>Output: {perThousand(offering.completion) ?? "unknown"} / 1K tokens</div>
                  {offering.estimate && (
                    <div className="font-sans text-text-3">
                      Input estimate: {offering.estimate.tokens} tokens / page; excludes output.
                      {" "}{offering.estimate.assumptions} Source: {offering.estimate.source}
                    </div>
                  )}
                </>
              ) : (
                <span className="text-warning">unpriced — billing basis or rate unknown</span>
              )}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

// DocumentsPanel shows what this gateway read and what reading it cost.
export function DocumentsPanel() {
  const enabled = useGatewayAccess();
  const activity = useQuery({
    ...queries.documentActivity(),
    enabled,
  });
  const models = useQuery({
    ...queries.models(),
    enabled,
  });

  const rows = extractions(activity.data ?? []);

  let body: ReactNode;
  if (!enabled) {
    body = (
      <p className="text-base text-text-3">
        Connect this console to the gateway to read its document activity.
      </p>
    );
  } else if (activity.error) {
    body =
      activity.error instanceof ApiError && activity.error.needsKey ? (
        <p className="text-base text-text-3">{accessMessage(activity.error, "activity:read")}</p>
      ) : (
        <QueryError what="document activity" error={activity.error} onRetry={() => void activity.refetch()} />
      );
  } else if (activity.isPending) {
    body = <TableSkeleton columns={6} />;
  } else if (rows.length === 0) {
    body = (
      <Empty icon={ScanText}>
        No request in this window attached a document. A chat request carries
        one by naming the file-parser plugin.
      </Empty>
    );
  } else {
    body = (
      <div className="flex flex-col gap-3">
        <ExtractionRows records={rows} />
        <DataTableFooter
          loaded={rows.length}
          unit={{ one: "read", other: "reads" }}
          bound={DOCUMENT_ACTIVITY_LIMIT}
          hasMore={(activity.data ?? []).length >= DOCUMENT_ACTIVITY_LIMIT}
        />
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-3">
        <h2 className="text-sm font-medium text-text-2">Document reads</h2>
        {body}
      </section>
      <section className="flex flex-col gap-3">
        <h2 className="text-sm font-medium text-text-2">
          Recognition billing
        </h2>
        <p className="text-sm text-text-3">
          The local engine has no provider charge. Provider recognition uses the
          catalog’s declared page or token billing units. Input estimates exclude
          output and never determine the billed amount.
        </p>
        {/* A failed catalog read is not a catalog without recognition. */}
        {models.data ? (
          <RecognitionPrices offerings={recognitionOfferings(models.data)} />
        ) : models.error ? (
          models.error instanceof ApiError && models.error.needsKey ? (
            <p className="text-sm text-text-3">{accessMessage(models.error, "models:read")}</p>
          ) : (
            <QueryError
              what="the model catalog"
              error={models.error}
              onRetry={() => void models.refetch()}
              variant="inline"
            />
          )
        ) : (
          enabled && <p className="text-sm text-text-3">Reading the catalog…</p>
        )}
      </section>
    </div>
  );
}
