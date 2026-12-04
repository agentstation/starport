import { Link } from "@tanstack/react-router";
import { MessageSquare, SplitSquareHorizontal } from "lucide-react";
import { useMemo } from "react";

import {
  credentialSourcePill,
  providerCredentialPill,
  SourcePill,
} from "@/components/credentials/SourcePill";
import { operationLabel } from "@/components/models/ModelsTable";
import {
  CircuitPill,
  circuitWords,
  NOT_CHECKED,
  RoutingPill,
  routingWords,
  termLabel,
} from "@/components/providers/OfferingState";
import { Button } from "@/components/ui/button";
import { DataTable, dataColumns, type DataColumn } from "@/components/ui/DataTable";
import { MiddleTruncate } from "@/components/ui/MiddleTruncate";
import { Pill } from "@/components/ui/Pill";
import type {
  Model,
  ModelOffering,
  ProviderOfferingStatus,
  ProviderRuntimeStatus,
} from "@/lib/api";
import {
  formatContext,
  formatCount,
  formatPriceLine,
  formatPricePerM,
  formatUnitPrice,
  providerLabel,
} from "@/lib/format";
import { operationsOf, type ChatReadiness } from "@/lib/modelFilter";
import { providerHasCredential } from "@/lib/providerCredential";

// --- Actions: Open in chat seeds the composer's model; Compare lands
// in chat with compare mode seeded from the same model. Open in chat is the
// page's primary action only when a provider with a usable credential serves
// the model. Otherwise it is a secondary action, and the readiness note the
// page shows under the header says why a send would fail.

export function ModelActions({ modelId, readiness }: { modelId: string; readiness?: ChatReadiness }) {
  const ready = readiness?.state === "ready";
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-2">
      <Button
        nativeButton={false}
        variant={ready ? "default" : "outline"}
        size="lg"
        render={<Link to="/chat" search={{ model: modelId }} data-testid="open-in-chat" />}
      >
        <MessageSquare aria-hidden="true" data-icon="inline-start" />
        Open in chat
      </Button>
      <Button
        nativeButton={false}
        variant="outline"
        size="lg"
        render={
          <Link
            to="/chat"
            search={{ model: modelId, compare: true }}
            data-testid="add-to-comparison"
          />
        }
      >
        <SplitSquareHorizontal aria-hidden="true" data-icon="inline-start" />
        Compare
      </Button>
    </div>
  );
}

// --- Capability tiers: chips grouped by how much they say about the
// model. Modalities describe the interface, capabilities the tiered
// features routing cares about, and parameters the long tail. Every chip is
// a neutral pill: a chip states a fact about the model, and DESIGN.md keeps
// color for state and amber for the action a reader can take.

export type CapabilityTier = {
  tier: "modalities" | "operations" | "capabilities" | "parameters";
  chips: string[];
};

const CORE_CAPABILITIES = ["tools", "reasoning", "structured_outputs"];

export function capabilityTiers(model: Model): CapabilityTier[] {
  const tiers: CapabilityTier[] = [];
  const inputs = model.architecture?.input_modalities ?? [];
  const outputs = model.architecture?.output_modalities ?? [];
  const modalities = [
    ...inputs.map((modality) => `${modality} in`),
    ...outputs.map((modality) => `${modality} out`),
  ];
  if (modalities.length > 0) tiers.push({ tier: "modalities", chips: modalities });

  // The operations say which path serves this model. Modalities alone leave
  // that open: a model that emits a picture may serve it on the chat path or
  // on the image path, and a caller has to pick one.
  const operations = operationsOf(model);
  if (operations.length > 0) {
    tiers.push({ tier: "operations", chips: operations.map(operationLabel) });
  }

  const params = model.supported_parameters ?? [];
  const capabilities = CORE_CAPABILITIES.filter((capability) =>
    capability === "reasoning"
      ? params.includes("reasoning") || params.includes("include_reasoning")
      : params.includes(capability),
  );
  if (capabilities.length > 0) {
    tiers.push({
      tier: "capabilities",
      chips: capabilities.map((capability) => capability.replaceAll("_", " ")),
    });
  }

  const rest = params.filter(
    (parameter) =>
      !CORE_CAPABILITIES.includes(parameter) &&
      parameter !== "include_reasoning",
  );
  if (rest.length > 0) {
    tiers.push({
      tier: "parameters",
      chips: rest.map((parameter) => parameter.replaceAll("_", " ")),
    });
  }
  return tiers;
}

// TIER_LABELS name each chip row. A row of bare chips leaves a reader to
// guess whether "image out" is a modality or an operation.
const TIER_LABELS: Record<CapabilityTier["tier"], string> = {
  modalities: "Modalities",
  operations: "Operations",
  capabilities: "Capabilities",
  parameters: "Parameters",
};

export function CapabilityChips({ model }: { model: Model }) {
  const tiers = capabilityTiers(model);
  if (tiers.length === 0) return null;
  return (
    <div className="flex flex-col gap-1.5">
      {tiers.map(({ tier, chips }) => (
        <div
          key={tier}
          role="group"
          aria-label={TIER_LABELS[tier]}
          className="flex flex-wrap items-center gap-1.5"
        >
          <span className="w-24 shrink-0 text-xs text-text-3">
            {TIER_LABELS[tier]}
          </span>
          {chips.map((chip) => (
            <Pill key={chip} tone="neutral">
              {chip}
            </Pill>
          ))}
        </div>
      ))}
    </div>
  );
}

// --- Offering table: one row per provider offering, doubling as a
// routing preview — the circuit column reads the same live states the
// router admits attempts against.

export function offeringCircuit(
  providers: ProviderRuntimeStatus[] | undefined,
  offering: ModelOffering,
): string | undefined {
  const runtime = providers?.find(
    (candidate) => candidate.provider_id === offering.provider,
  );
  return runtime?.offerings?.find(
    (candidate) => candidate.provider_model_id === offering.provider_model_id,
  )?.state;
}

// offeringRuntime finds the live projection of one offering. Circuit state,
// routing state, and the reason each come from it, and each stays a value of
// its own: a router that refuses a route says nothing about the circuit, and
// an open circuit says nothing about the credential that pays.
export function offeringRuntime(
  providers: ProviderRuntimeStatus[] | undefined,
  offering: ModelOffering,
): ProviderOfferingStatus | undefined {
  return providers
    ?.find((candidate) => candidate.provider_id === offering.provider)
    ?.offerings?.find(
      (candidate) => candidate.provider_model_id === offering.provider_model_id,
    );
}

// offeringCredential reads the credential posture of the provider behind
// this offering: its environment credential and its shared count.
// Availability is credential-specific: the same offering is usable for a
// deployment that holds a working credential and unusable for one that does
// not, and no catalog fact states that.
export function offeringCredential(
  providers: ProviderRuntimeStatus[] | undefined,
  offering: ModelOffering,
): OfferingCredential | undefined {
  return providers?.find((candidate) => candidate.provider_id === offering.provider);
}

type OfferingCredential = Pick<ProviderRuntimeStatus, "operator_credential" | "shared_credentials">;

// offeringAvailability summarizes a model's live routability: how many
// of its offerings sit on circuits the router still admits attempts
// against (healthy or half-open).
export function offeringAvailability(
  model: Model,
  providers: ProviderRuntimeStatus[] | undefined,
): { total: number; available: number } {
  const offerings = model.offerings ?? [];
  const available = offerings.filter((offering) => {
    const state = offeringCircuit(providers, offering);
    return state === "healthy" || state === "half_open";
  }).length;
  return { total: offerings.length, available };
}

// unitPrice identifies search units, pages, or token billing for one offering.
function unitPrice(offering: ModelOffering): string {
  const searchUnit = formatUnitPrice(offering.pricing?.search_unit);
  if (searchUnit !== null) return `${searchUnit} / search`;
  if (offering.billing?.recognition?.basis === "tokens") return "Token billing";
  const page = offering.billing?.recognition?.basis === "pages"
    ? formatUnitPrice(offering.pricing?.page_input) : null;
  if (page !== null) return `${page} / page`;
  return "\u2014";
}

// OfferingRow is one offering with the live state the page joins to it. The
// join runs once per render of the table, so a cell reads a field and holds
// no lookup of its own.
type OfferingRow = {
  offering: ModelOffering;
  credential: OfferingCredential | undefined;
  circuit: string | undefined;
  routing: string | undefined;
};

function offeringRows(
  offerings: ModelOffering[],
  providers: ProviderRuntimeStatus[] | undefined,
): OfferingRow[] {
  return offerings.map((offering) => {
    const credential = offeringCredential(providers, offering);
    const runtime = offeringRuntime(providers, offering);
    return {
      offering,
      credential,
      // A circuit records the requests a credential made. With no credential
      // the gateway sent none, so the circuit reads Not checked, not Healthy.
      // A shared credential makes requests too, and an unread shared plane
      // claims nothing either way.
      circuit:
        credential && providerHasCredential(credential) !== false ? runtime?.state : NOT_CHECKED,
      routing: runtime?.routing?.state,
    };
  });
}

const DASH = "\u2014";

// offeringCredentialPill is the credential pill of one offering row. A
// provider that the status read does not list keeps the Not set pill it
// showed before the shared plane joined the rule.
function offeringCredentialPill(row: OfferingRow): ReturnType<typeof providerCredentialPill> {
  return row.credential
    ? providerCredentialPill(row.credential)
    : credentialSourcePill(undefined, false);
}
const NUMBER_CELL = "tabular-nums text-text-2";

const offeringColumn = dataColumns<OfferingRow>();

// The columns rank by what a reader compares first: the provider, then the
// price, then whether a request can go out (credential, circuit), then the
// routing verdict and the exact ID, then the catalog limits. A narrow screen
// drops the highest tier first, so a phone keeps provider and price. Each
// state column holds its longest pill ("Not reported") with the cell
// padding, and tiers 1 to 4 sum to 1,120px, so a 1440 screen shows them all.
const OFFERING_COLUMNS: DataColumn<OfferingRow>[] = offeringColumn.columns([
  offeringColumn.accessor((row) => providerLabel(row.offering.provider, row.offering.provider_name), {
    id: "provider",
    header: "Provider",
    sortFn: "alphanumeric",
    size: 140,
    minSize: 120,
    meta: { flex: true },
    cell: ({ row, getValue }) => (
      <Link
        to="/providers/$providerId"
        params={{ providerId: row.original.offering.provider }}
        className="inline-flex items-center text-text-1 transition-colors duration-150 ease-standard hover:text-accent-link max-md:min-h-11 max-md:min-w-11"
      >
        {getValue()}
      </Link>
    ),
  }),
  offeringColumn.accessor((row) => formatPriceLine(row.offering.pricing?.prompt, row.offering.pricing?.completion), {
    id: "price",
    header: "Price / M",
    enableSorting: false,
    size: 200,
    minSize: 150,
    meta: { align: "end", priority: 1 },
    cell: ({ getValue }) => (
      <span data-testid="offering-price" className="font-mono text-xs text-text-2">
        {getValue()}
      </span>
    ),
  }),
  offeringColumn.accessor((row) => offeringCredentialPill(row).label, {
    id: "credential",
    header: "Credential",
    sortFn: "alphanumeric",
    size: 130,
    minSize: 100,
    meta: { priority: 2 },
    cell: ({ row }) => {
      const { label, tone, title } = offeringCredentialPill(row.original);
      return (
        <span data-testid="offering-credential">
          <SourcePill label={label} tone={tone} title={title} />
        </span>
      );
    },
  }),
  offeringColumn.accessor((row) => circuitWords(row.circuit).label, {
    id: "circuit",
    header: "Circuit",
    sortFn: "alphanumeric",
    size: 130,
    minSize: 100,
    meta: { priority: 2 },
    cell: ({ row }) => (
      <span data-testid="offering-circuit">
        <CircuitPill state={row.original.circuit} />
      </span>
    ),
  }),
  offeringColumn.accessor((row) => routingWords(row.routing).label, {
    id: "routing",
    header: "Routing",
    sortFn: "alphanumeric",
    size: 130,
    minSize: 100,
    meta: { priority: 3 },
    cell: ({ row }) => (
      <span data-testid="offering-routing">
        <RoutingPill state={row.original.routing} />
      </span>
    ),
  }),
  offeringColumn.accessor((row) => row.offering.provider_model_id, {
    id: "provider-model-id",
    header: "Provider model ID",
    sortFn: "alphanumeric",
    size: 170,
    minSize: 120,
    meta: { priority: 3 },
    cell: ({ getValue }) => (
      <span className="block min-w-0 text-xs text-text-3">
        <MiddleTruncate value={getValue()} />
      </span>
    ),
  }),
  offeringColumn.accessor((row) => row.offering.context_length ?? undefined, {
    id: "context",
    header: "Context",
    sortFn: "basic",
    sortUndefined: "last",
    size: 100,
    minSize: 80,
    meta: { align: "end", priority: 4, className: NUMBER_CELL },
    cell: ({ getValue }) => formatContext(getValue()),
  }),
  offeringColumn.accessor((row) => termLabel(row.offering.lifecycle), {
    id: "lifecycle",
    header: "Lifecycle",
    sortFn: "alphanumeric",
    size: 120,
    minSize: 100,
    meta: { priority: 4, className: "text-xs text-text-3" },
    cell: ({ getValue }) => <span data-testid="offering-lifecycle">{getValue()}</span>,
  }),
  offeringColumn.accessor((row) => termLabel(row.offering.availability), {
    id: "availability",
    header: "Availability",
    sortFn: "alphanumeric",
    size: 110,
    minSize: 100,
    meta: { priority: 5, className: "text-xs text-text-3" },
    cell: ({ getValue }) => <span data-testid="offering-availability">{getValue()}</span>,
  }),
  offeringColumn.accessor((row) => row.offering.max_completion_tokens ?? undefined, {
    id: "max-out",
    header: "Max out",
    sortFn: "basic",
    sortUndefined: "last",
    size: 90,
    minSize: 80,
    meta: { align: "end", priority: 5, className: NUMBER_CELL },
    cell: ({ getValue }) => {
      const value = getValue();
      return value ? formatCount(value) : DASH;
    },
  }),
  offeringColumn.accessor((row) => row.offering.pricing?.cache_read, {
    id: "cache-read",
    header: "Cache read / M",
    enableSorting: false,
    size: 120,
    minSize: 100,
    meta: { align: "end", priority: 5 },
    cell: ({ getValue }) => (
      <span className="font-mono text-xs text-text-2">{formatPricePerM(getValue()) ?? DASH}</span>
    ),
  }),
  offeringColumn.accessor((row) => unitPrice(row.offering), {
    id: "unit-price",
    header: "Unit price",
    enableSorting: false,
    size: 130,
    minSize: 100,
    meta: { align: "end", priority: 5 },
    cell: ({ getValue }) => <span className="font-mono text-xs text-text-2">{getValue()}</span>,
  }),
  offeringColumn.accessor((row) => row.offering.max_documents ?? undefined, {
    id: "max-docs",
    header: "Max docs",
    sortFn: "basic",
    sortUndefined: "last",
    size: 90,
    minSize: 80,
    meta: { align: "end", priority: 5, className: NUMBER_CELL },
    cell: ({ getValue }) => {
      const value = getValue();
      return value ? formatCount(value) : DASH;
    },
  }),
]);

// Some columns hold a fact only a few operations carry: a cache-read price,
// a per-search or per-page price, a document bound. Each shows only when an
// offering of this model has a value, so a chat model's table carries no
// column of dashes.
const OPTIONAL_COLUMNS: Record<string, (offering: ModelOffering) => boolean> = {
  "cache-read": (offering) => formatPricePerM(offering.pricing?.cache_read) !== null,
  "unit-price": (offering) => unitPrice(offering) !== DASH,
  "max-docs": (offering) => Boolean(offering.max_documents),
};

export function OfferingTable({
  model,
  providers,
  generation,
}: {
  model: Model;
  providers: ProviderRuntimeStatus[] | undefined;
  // generation is the catalog generation the offering facts came from. It is
  // the provenance of every row: a reader who compares two deployments needs
  // to know which catalog each one read.
  generation?: string;
}) {
  const offerings = useMemo(() => model.offerings ?? [], [model.offerings]);
  const rows = useMemo(() => offeringRows(offerings, providers), [offerings, providers]);
  const columns = useMemo(
    () =>
      OFFERING_COLUMNS.filter((column) => {
        const has = column.id ? OPTIONAL_COLUMNS[column.id] : undefined;
        return !has || offerings.some(has);
      }),
    [offerings],
  );
  if (offerings.length === 0) {
    return (
      <p className="text-sm text-text-3">
        No provider currently offers this model.
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-2">
      <DataTable
        aria-label="Offerings"
        columns={columns}
        data={rows}
        getRowId={(row) => `${row.offering.provider}/${row.offering.provider_model_id}`}
      />
      <p data-testid="offering-provenance" className="min-w-0 text-xs text-text-3">
        {generation ? (
          <>
            These offerings come from catalog generation{" "}
            <span className="inline-flex max-w-full align-bottom text-text-2">
              <MiddleTruncate value={generation} tail={6} />
            </span>
            .
          </>
        ) : (
          "The catalog generation behind these offerings is not reported."
        )}
      </p>
    </div>
  );
}

// --- Lineage: family, root, and parent links into the models list
// query until dedicated family pages exist.

export function lineageLinks(
  model: Model,
): Array<{ label: string; query: string }> {
  const lineage = model.lineage;
  if (!lineage) return [];
  const links: Array<{ label: string; query: string }> = [];
  if (lineage.family) links.push({ label: `family: ${lineage.family}`, query: lineage.family });
  if (lineage.parent && lineage.parent !== model.id) {
    links.push({ label: `parent: ${lineage.parent}`, query: lineage.parent });
  }
  if (
    lineage.root &&
    lineage.root !== model.id &&
    lineage.root !== lineage.parent
  ) {
    links.push({ label: `root: ${lineage.root}`, query: lineage.root });
  }
  return links;
}

// LineageLinks renders inline so the route can set them in its facts row. Each
// link is a 44px target below md (DESIGN.md), like any other control.
export function LineageLinks({ model }: { model: Model }) {
  const links = lineageLinks(model);
  if (links.length === 0) return null;
  return (
    <>
      {links.map(({ label, query }) => (
        <Link
          key={label}
          to="/models"
          search={{ q: query }}
          className="inline-flex items-center text-accent-link transition-colors duration-150 ease-standard hover:underline max-md:min-h-11"
        >
          {label}
        </Link>
      ))}
    </>
  );
}
