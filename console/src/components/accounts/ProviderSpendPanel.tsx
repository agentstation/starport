import { useQuery } from "@tanstack/react-query";

import { RelativeTime } from "@/components/ui/RelativeTime";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { QueryError } from "@/components/ui/QueryError";
import { ApiError, type ProviderUsage } from "@/lib/api";
import { formatCount, formatNanoUSD } from "@/lib/format";
import { queries } from "@/lib/queries";

// ProviderSpendPanel shows where one account's spend went: its recorded
// requests in the gateway's rollup window, grouped by the provider that
// served them. The rollup walks a bounded number of records, so a window
// it could not finish says so under the table rather than passing a short
// count off as the whole.
export function ProviderSpendPanel({ accountId }: { accountId: string }) {
  const usage = useQuery(queries.accountProviderUsage(accountId));

  let body: React.ReactNode;
  if (usage.isPending) {
    body = <span className="text-sm text-text-3">Reading provider spend…</span>;
  } else if (usage.error) {
    body =
      usage.error instanceof ApiError && usage.error.needsKey ? (
        <span className="text-sm text-text-3">
          Reading provider spend needs an admin-scoped key.
        </span>
      ) : (
        <QueryError
          what="provider spend"
          error={usage.error}
          onRetry={() => void usage.refetch()}
          variant="inline"
        />
      );
  } else {
    const rows = [...(usage.data.data ?? [])].sort(
      (a, b) => b.spend_nano_usd - a.spend_nano_usd || a.provider.localeCompare(b.provider),
    );
    const withoutCost = rows.reduce((sum, row) => sum + (row.requests_without_cost ?? 0), 0);
    body =
      rows.length === 0 ? (
        <span className="text-sm text-text-3">
          No request reached a provider for this account in the window.
        </span>
      ) : (
        <Table density="compact" aria-label="Provider spend">
          <TableHeader>
            <TableRow>
              <TableHead>Provider</TableHead>
              <TableHead numeric>Requests</TableHead>
              <TableHead numeric>Errors</TableHead>
              <TableHead numeric>Tokens</TableHead>
              <TableHead numeric>Spend</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((row) => (
              <ProviderRow key={row.provider} row={row} />
            ))}
          </TableBody>
        </Table>
      );
    const notes: string[] = [];
    if (usage.data.truncated) {
      notes.push("The rollup stopped at its record bound, so these rows understate the window.");
    }
    if (withoutCost > 0) {
      notes.push(`${formatCount(withoutCost)} requests without a price are not in the spend.`);
    }
    body = (
      <>
        {body}
        <span className="text-xs text-text-3">
          {usage.data.window?.since ? (
            <>
              Requests since <RelativeTime iso={usage.data.window.since} />.
            </>
          ) : null}
          {notes.map((note) => (
            <span key={note} className="block">
              {note}
            </span>
          ))}
        </span>
      </>
    );
  }

  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-xs font-medium text-text-2">Provider spend</span>
      {body}
    </div>
  );
}

function ProviderRow({ row }: { row: ProviderUsage }) {
  return (
    <TableRow>
      <TableCell kind="code" tone="primary">{row.provider}</TableCell>
      <TableCell numeric>{formatCount(row.requests)}</TableCell>
      <TableCell numeric tone={row.errors > 0 ? "error" : "muted"}>
        {formatCount(row.errors)}
      </TableCell>
      <TableCell numeric>{formatCount(row.tokens?.total ?? 0)}</TableCell>
      <TableCell numeric tone="primary">{formatNanoUSD(row.spend_nano_usd)}</TableCell>
    </TableRow>
  );
}
