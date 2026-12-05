import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { LayoutTemplate, Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import type { RowData, TableFeatures } from "@tanstack/react-table";

import { AccountPolicyPanel } from "@/components/accounts/AccountPolicyPanel";
import { AccountTemplatesPanel } from "@/components/accounts/AccountTemplatesPanel";
import { CreateAccountModal } from "@/components/accounts/CreateAccountModal";
import { DeleteAccountModal } from "@/components/accounts/DeleteAccountModal";
import { ProviderSpendPanel } from "@/components/accounts/ProviderSpendPanel";
import { ByokPanel } from "@/components/credentials/ByokPanel";
import { BudgetLine } from "@/components/ui/BudgetLine";
import { DataTable, dataColumns } from "@/components/ui/DataTable";
import { Field, GhostButton, PrimaryButton, RowAction } from "@/components/ui/Form";
import { Select } from "@/components/ui/Select";
import { Sheet, SheetBody, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { TableSkeleton } from "@/components/ui/skeleton";
import { RelativeTime } from "@/components/ui/RelativeTime";
import { IconButton } from "@/components/ui/IconButton";
import { QueryError } from "@/components/ui/QueryError";
import { PageHeader } from "@/components/shell/PageHeader";
import {
  accessMessage,
  ApiError,
  CREDENTIAL_STRATEGY_LABELS,
  DEFAULT_ACCOUNT_ID,
  updateAccount,
  type CredentialStrategy,
  type GatewayKey,
  type Account,
  type AccountLimits,
} from "@/lib/api";
import { queries, settle } from "@/lib/queries";
import { oneOf, optionalString } from "@/lib/search";
import {
  formatCount,
  formatNanoUSD,
  formatWindow,
} from "@/lib/format";
import { useAdminReadOnly, useGatewayAccess } from "@/lib/useGatewayAccess";
import { announce } from "@/lib/mutations";

// An account is the unit an operator governs. Keys belong to one, limits meter
// the sum across all of its keys, and the provider credentials it brings for
// itself — its BYOK — belong to it rather than to any key it holds. That is why
// BYOK is here and on no other screen: the deployment-wide credential an
// operator applies belongs to no account and is edited on the provider itself.
//
// "Account" is the one word, on screen and on the wire (`account_id`). It is
// deliberately not "tenant": a tenant connotes allocated compute, while this
// unit carries identity, limits, and credential policy.

// The open account and the open panel live in the address, so a reload
// or a shared link lands on the same view.
const PANELS = ["create", "templates"] as const;
type AccountsSearch = { selected?: string; panel?: (typeof PANELS)[number] };

export const Route = createFileRoute("/accounts")({
  component: AccountsPage,
  loader: ({ context }) =>
    settle(
      context.queryClient.ensureQueryData(queries.accounts()),
      context.queryClient.ensureQueryData(queries.keys()),
    ),
  validateSearch: (search: Record<string, unknown>): AccountsSearch => ({
    selected: optionalString(search.selected),
    panel: oneOf(PANELS, search.panel),
  }),
});

const STRATEGIES = Object.keys(CREDENTIAL_STRATEGY_LABELS) as CredentialStrategy[];

// LimitChips states the account ceiling. It is not a key's ceiling: a request
// from any key in the account counts against these, and a key with its own
// limit satisfies both.
function LimitChips({ limits }: { limits: AccountLimits | null | undefined }) {
  const chips: string[] = [];
  if (limits?.requests?.limit) {
    chips.push(
      `${formatCount(limits.requests.limit)} req/${formatWindow(limits.requests.window_seconds)}`,
    );
  }
  if (limits?.spend?.limit) {
    chips.push(`${formatNanoUSD(limits.spend.limit)}/${limits.spend.interval}`);
  }
  if (limits?.tokens?.limit) {
    chips.push(
      `${formatCount(limits.tokens.limit)} tok/${limits.tokens.interval}`,
    );
  }
  if (chips.length === 0) return <span className="text-text-3">no ceiling</span>;
  return (
    <div className="flex flex-wrap gap-1">
      {chips.map((chip) => (
        <span
          key={chip}
          className="inline-flex h-5 items-center whitespace-nowrap rounded-xs bg-bg-raised px-1.5 text-xs text-text-3"
        >
          {chip}
        </span>
      ))}
    </div>
  );
}

// BudgetMeters draws the current-window meter under each budget chip. The
// listing carries the readings, so the table shows them without a detail
// read per row.
function BudgetMeters({ budgets }: { budgets: Account["budgets"] }) {
  if (!budgets?.spend && !budgets?.tokens) return null;
  return (
    <div className="flex flex-col gap-1">
      {budgets.spend && (
        <BudgetLine usage={budgets.spend} render={formatNanoUSD} unit="spend" />
      )}
      {budgets.tokens && (
        <BudgetLine
          usage={budgets.tokens}
          render={(value) => `${formatCount(value)} tok`}
          unit="tokens"
        />
      )}
    </div>
  );
}

// --- Account detail ---

function AccountDetail({
  account,
  keys,
  onClose,
}: {
  account: Account;
  keys: GatewayKey[];
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const readOnly = useAdminReadOnly();
  const [strategyError, setStrategyError] = useState<string | null>(null);

  const strategy = useMutation({
    mutationFn: (next: CredentialStrategy) =>
      updateAccount(account.id, { credential_strategy: next }),
    onSuccess: async () => {
      setStrategyError(null);
      await queryClient.invalidateQueries({ queryKey: queries.accounts().queryKey });
    },
    onError: (error) =>
      setStrategyError(error instanceof Error ? error.message : String(error)),
  });

  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <SheetContent>
        <SheetHeader>
          <SheetTitle>{account.name || account.id}</SheetTitle>
        </SheetHeader>
        <SheetBody>
          <div className="flex flex-col gap-5">
            <div className="flex flex-col gap-1">
              <span className="text-xs font-medium text-text-2">Account ID</span>
              <span className="font-mono text-sm text-text-1">{account.id}</span>
              <span className="text-xs text-text-3">
                created <RelativeTime iso={account.created_at} />
              </span>
            </div>

            <Field
              label="Credential strategy"
              hint="Which credentials serve this account, and in which order."
            >
              <Select
                value={account.credential_strategy ?? "operator_first"}
                onChange={(event) =>
                  strategy.mutate(event.target.value as CredentialStrategy)
                }
                disabled={strategy.isPending || readOnly}
                aria-label="Credential strategy"
              >
                {STRATEGIES.map((option) => (
                  <option key={option} value={option}>
                    {CREDENTIAL_STRATEGY_LABELS[option]}
                  </option>
                ))}
              </Select>
            </Field>
            {strategyError && (
              <p className="text-xs text-error">Update failed: {strategyError}</p>
            )}

            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-text-2">Account limits</span>
              <LimitChips limits={account.limits} />
              <BudgetMeters budgets={account.budgets} />
              <span className="text-xs text-text-3">
                Metered across every key in the account. A key with its own limit
                satisfies both.
              </span>
            </div>

            <ProviderSpendPanel accountId={account.id} />

            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-text-2">
                Gateway API keys ({formatCount(keys.length)})
              </span>
              {keys.length === 0 ? (
                <span className="text-sm text-text-3">
                  No key names this account yet.
                </span>
              ) : (
                <ul className="flex flex-col gap-1">
                  {keys.map((apiKey) => (
                    <li
                      key={apiKey.id}
                      className="flex items-center gap-2 rounded-sm border border-border-1 bg-bg-panel px-3 py-2 text-sm"
                    >
                      <span className="truncate text-text-1">
                        {apiKey.name || apiKey.id}
                      </span>
                      {apiKey.active === false && (
                        <span className="inline-flex h-5 items-center rounded-xs bg-bg-raised px-1.5 text-xs text-text-3">
                          disabled
                        </span>
                      )}
                    </li>
                  ))}
                </ul>
              )}
              <Link
                to="/keys"
                className="inline-flex min-h-6 items-center self-start text-xs text-accent-link transition-colors duration-150 ease-standard hover:underline max-md:min-h-11"
              >
                Manage keys →
              </Link>
            </div>

            {/* The key remounts the policy drafts when the operator opens a
                different account in the same panel position. */}
            <AccountPolicyPanel key={account.id} account={account} />

            <ByokPanel accountId={account.id} />
          </div>
        </SheetBody>
      </SheetContent>
    </Sheet>
  );
}

// --- Page ---

// AccountsTableMeta is what a cell needs from the page: the row actions and
// the key count of each account. It travels through table.options.meta so
// the columns stay module-level and a control inside a cell keeps its focus.
type AccountsTableMeta = {
  select: (accountId: string) => void;
  remove: (account: Account) => void;
  keyCount: (accountId: string) => number;
  // readOnly leaves out the delete control: an auditor reads every account
  // and changes none.
  readOnly: boolean;
};

declare module "@tanstack/react-table" {
  interface TableMeta<in out TFeatures extends TableFeatures, in out TData extends RowData> {
    accounts?: AccountsTableMeta;
  }
}

function accountsMeta(table: { options: { meta?: { accounts?: AccountsTableMeta } } }): AccountsTableMeta {
  const meta = table.options.meta?.accounts;
  if (!meta) throw new Error("accounts table rendered without its meta");
  return meta;
}

const accountColumns = dataColumns<Account>();
// Default widths sum to 880px. A narrower table drops columns by priority
// (DESIGN.md dense tables): the account and the row actions always show,
// then the key count, the name, the limits, and the credential strategy.
// Each threshold holds the widths of every column at or above its priority.
const ACCOUNT_COLUMNS = accountColumns.columns([
  accountColumns.accessor((account) => account.id, {
    id: "account",
    header: "Account",
    sortFn: "alphanumeric",
    size: 180,
    minSize: 160,
    meta: { flex: true },
    cell: ({ row, table }) => (
      <span className="flex min-w-0 items-center gap-2">
        <button
          type="button"
          onClick={() => accountsMeta(table).select(row.original.id)}
          className="-my-0.5 min-h-6 min-w-6 truncate text-left font-mono text-xs text-accent-link transition-colors duration-150 ease-standard hover:underline max-md:-my-2.5 max-md:min-h-11 max-md:min-w-11"
        >
          {row.original.id}
        </button>
        {row.original.id === DEFAULT_ACCOUNT_ID && (
          <span className="inline-flex h-5 shrink-0 items-center rounded-xs bg-bg-raised px-1.5 text-xs text-text-3">
            canonical
          </span>
        )}
      </span>
    ),
  }),
  accountColumns.accessor((account) => account.name || "", {
    id: "name",
    header: "Name",
    sortFn: "alphanumeric",
    size: 160,
    minSize: 120,
    meta: { minTableWidth: 560, className: "truncate text-text-2" },
    cell: ({ getValue }) => getValue() || "—",
  }),
  accountColumns.display({
    id: "credentials",
    header: "Credentials",
    size: 160,
    minSize: 140,
    meta: { minTableWidth: 900, className: "text-xs text-text-3" },
    cell: ({ row }) =>
      CREDENTIAL_STRATEGY_LABELS[row.original.credential_strategy ?? "operator_first"],
  }),
  accountColumns.display({
    id: "limits",
    header: "Limits",
    size: 200,
    minSize: 160,
    meta: { minTableWidth: 740 },
    cell: ({ row }) => (
      <div>
        <LimitChips limits={row.original.limits} />
        <BudgetMeters budgets={row.original.budgets} />
      </div>
    ),
  }),
  accountColumns.display({
    id: "keys",
    header: "Keys",
    size: 70,
    minSize: 60,
    meta: { align: "end", minTableWidth: 380, className: "tabular-nums text-text-2" },
    cell: ({ row, table }) => formatCount(accountsMeta(table).keyCount(row.original.id)),
  }),
  accountColumns.display({
    id: "actions",
    size: 110,
    minSize: 110,
    cell: ({ row, table }) => {
      const account = row.original;
      return (
        <div className="flex items-center justify-end gap-1">
          <RowAction onClick={() => accountsMeta(table).select(account.id)}>open</RowAction>
          {account.id !== DEFAULT_ACCOUNT_ID && !accountsMeta(table).readOnly && (
            <IconButton
              onClick={() => accountsMeta(table).remove(account)}
              label={`Delete the ${account.id} account`}
              variant="destructive"
            >
              <Trash2 className="size-3.5" />
            </IconButton>
          )}
        </div>
      );
    },
  }),
]);

function AccountsPage() {
  const access = useGatewayAccess();
  // An auditor reads every account and changes none, so the create and
  // delete controls stay out of the page.
  const readOnly = useAdminReadOnly();
  const queryClient = useQueryClient();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const setSearch = (patch: Partial<AccountsSearch>) =>
    void navigate({
      search: (previous: AccountsSearch) => ({ ...previous, ...patch }),
      replace: true,
    });
  const selected = search.selected ?? null;
  const creating = search.panel === "create";
  const managingTemplates = search.panel === "templates";
  const setSelected = (accountId: string | null) =>
    setSearch({ selected: accountId ?? undefined });
  const setCreating = (open: boolean) => setSearch({ panel: open ? "create" : undefined });
  const setManagingTemplates = (open: boolean) =>
    setSearch({ panel: open ? "templates" : undefined });

  const accounts = useQuery({
    ...queries.accounts(),
    enabled: access,
  });
  const keys = useQuery({
    ...queries.keys(),
    enabled: access,
  });

  // A delete opens a dialog first; the write travels only from there.
  const [deleting, setDeleting] = useState<Account | null>(null);

  const rows = accounts.data ?? [];
  const keysFor = (accountId: string) =>
    (keys.data ?? []).filter(
      (apiKey) => (apiKey.account_id || DEFAULT_ACCOUNT_ID) === accountId,
    );

  let body: ReactNode;
  if (accounts.error) {
    body =
      accounts.error instanceof ApiError && accounts.error.needsKey ? (
        <p className="text-base text-text-3">{accessMessage(accounts.error, "admin")}</p>
      ) : (
        <QueryError
          what="accounts"
          error={accounts.error}
          onRetry={() => void accounts.refetch()}
        />
      );
  } else if (accounts.isPending) {
    body = <TableSkeleton columns={6} />;
  } else {
    body = (
      <DataTable
        aria-label="Accounts"
        columns={ACCOUNT_COLUMNS}
        data={rows}
        getRowId={(account) => account.id}
        rowTestId="account-row"
        meta={{
          accounts: {
            select: setSelected,
            remove: setDeleting,
            keyCount: (accountId) => keysFor(accountId).length,
            readOnly,
          },
        }}
      />
    );
  }

  const open = rows.find((account) => account.id === selected);

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Accounts"
        description="The accounts this gateway governs. An account owns its keys, its spending ceiling, and the provider credentials it brings for itself."
        actions={
          <div className="flex items-center gap-2">
            <GhostButton
              onClick={() => setSearch({ selected: undefined, panel: "templates" })}
            >
              <LayoutTemplate className="size-4" />
              Templates
            </GhostButton>
            {!readOnly && (
              <PrimaryButton onClick={() => setCreating(true)}>
                <Plus className="size-4" />
                New account
              </PrimaryButton>
            )}
          </div>
        }
      />
      {body}
      {managingTemplates && (
        <AccountTemplatesPanel onClose={() => setManagingTemplates(false)} />
      )}
      {!managingTemplates && open && (
        <AccountDetail
          account={open}
          keys={keysFor(open.id)}
          onClose={() => setSelected(null)}
        />
      )}
      {deleting && (
        <DeleteAccountModal
          account={deleting}
          keyCount={keysFor(deleting.id).length}
          onClose={() => setDeleting(null)}
          onDeleted={async () => {
            const accountId = deleting.id;
            setDeleting(null);
            announce(`Account ${accountId} deleted`);
            setSelected(null);
            await queryClient.invalidateQueries({ queryKey: queries.accounts().queryKey });
          }}
        />
      )}
      {creating && !readOnly && (
        <CreateAccountModal
          onClose={() => setCreating(false)}
          onCreated={async (account) => {
            setCreating(false);
            announce(`Account ${account.id} created`);
            await queryClient.invalidateQueries({ queryKey: queries.accounts().queryKey });
            setSelected(account.id);
          }}
        />
      )}
    </div>
  );
}

