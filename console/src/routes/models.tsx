import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { Search, SearchX } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";

import { ModelsTable } from "@/components/models/ModelsTable";
import { PageHeader } from "@/components/shell/PageHeader";
import { Button } from "@/components/ui/button";
import { Empty } from "@/components/ui/Empty";
import { FacetFilter } from "@/components/ui/FacetFilter";
import { QueryError } from "@/components/ui/QueryError";
import { accessMessage, ApiError } from "@/lib/api";
import { queries, settle } from "@/lib/queries";
import { formatCount, providerLabel } from "@/lib/format";
import { operationLabel } from "@/components/models/ModelsTable";
import { TableSkeleton } from "@/components/ui/skeleton";
import {
  authorIdsOf,
  facetValues,
  joinFacet,
  matches,
  type ModelsSearch,
  operationsOf,
  servingProviderCounts,
} from "@/lib/modelFilter";
import { useGatewayAccess } from "@/lib/useGatewayAccess";

// Filter state lives in the URL so a filtered view survives reload and
// pastes as a link. Empty params are dropped from the search string.
const MODALITIES = ["text", "image", "audio", "file", "video"] as const;
// A model that produces a picture or a spoken answer reaches a different
// path than a chat model, so what it emits is its own facet rather than a
// second reading of what it accepts.
const OUTPUT_MODALITIES = ["text", "image", "audio"] as const;
const CAPABILITIES = ["tools", "reasoning", "structured_outputs"] as const;

export const Route = createFileRoute("/models")({
  component: ModelsPage,
  loader: ({ context }) =>
    settle(
      context.queryClient.ensureQueryData(queries.models()),
      context.queryClient.ensureQueryData(queries.providerCatalog()),
    ),
  validateSearch: (search: Record<string, unknown>): ModelsSearch => {
    const str = (value: unknown) =>
      typeof value === "string" && value !== "" ? value : undefined;
    return {
      q: str(search.q),
      provider: str(search.provider),
      author: str(search.author),
      tag: str(search.tag),
      modality: str(search.modality),
      output: str(search.output),
      capability: str(search.capability),
      operation: str(search.operation),
    };
  },
});

const SEARCH_DEBOUNCE_MS = 200;

function ModelsPage() {
  const keyUsable = useGatewayAccess();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const searchRef = useRef<HTMLInputElement>(null);

  // The input edits a local draft; the URL (and the filter pass over
  // 400+ rows) follows after a debounce.
  const [draftQuery, setDraftQuery] = useState(search.q ?? "");
  useEffect(() => {
    setDraftQuery(search.q ?? "");
  }, [search.q]);
  useEffect(() => {
    if ((search.q ?? "") === draftQuery) return;
    const timer = setTimeout(() => {
      void navigate({
        search: (previous: ModelsSearch) => ({ ...previous, q: draftQuery || undefined }),
        replace: true,
      });
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [draftQuery, search.q, navigate]);

  const models = useQuery({
    ...queries.models(),
    enabled: keyUsable,
  });
  const catalog = useQuery({
    ...queries.providerCatalog(),
    enabled: keyUsable,
  });
  const providerNames = useMemo(
    () => new Map((catalog.data ?? []).map((entry) => [entry.id, entry.name])),
    [catalog.data],
  );

  // "/" focuses catalog search from anywhere on the page (DESIGN.md).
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
      searchRef.current?.focus();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  const setSearch = (patch: Partial<ModelsSearch>) => {
    void navigate({
      search: (previous: ModelsSearch) => ({ ...previous, ...patch }),
      replace: true,
    });
  };

  const all = useMemo(() => models.data ?? [], [models.data]);

  const providers = useMemo(
    () => servingProviderCounts(all).map(({ provider, count }) => ({
      value: provider,
      label: providerLabel(provider, providerNames.get(provider)),
      count,
    })),
    [all, providerNames],
  );

  const authors = useMemo(() => {
    const counts = new Map<string, { name: string; count: number }>();
    for (const model of all) {
      const named = new Map(
        (model.authors ?? []).map((author) => [author.id, author.name]),
      );
      for (const id of authorIdsOf(model)) {
        const entry = counts.get(id) ?? { name: named.get(id) ?? id, count: 0 };
        entry.count += 1;
        counts.set(id, entry);
      }
    }
    return [...counts.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([id, entry]) => ({
        value: id,
        label: entry.name,
        count: entry.count,
      }));
  }, [all]);

  const tags = useMemo(() => {
    const counts = new Map<string, number>();
    for (const model of all) {
      for (const tag of model.tags ?? []) {
        counts.set(tag, (counts.get(tag) ?? 0) + 1);
      }
    }
    return [...counts.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([tag, count]) => ({ value: tag, label: tag, count }));
  }, [all]);

  // The operation facet is built from the loaded catalog rather than from a
  // list written here. A fixed list would omit whatever operation the catalog
  // learns next, and the omission would read as a catalog that holds none.
  const operations = useMemo(() => {
    const counts = new Map<string, number>();
    for (const model of all) {
      for (const operation of operationsOf(model)) {
        counts.set(operation, (counts.get(operation) ?? 0) + 1);
      }
    }
    return [...counts.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([operation, count]) => ({
        value: operation,
        label: operationLabel(operation),
        count,
      }));
  }, [all]);

  const filtered = useMemo(
    () => all.filter((model) => matches(model, search)),
    [all, search],
  );

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Models"
        description="Every model this gateway can route, from the current Starmap snapshot."
      />
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-text-3"
          />
          <input
            ref={searchRef}
            type="search"
            placeholder="Search models  /"
            aria-label="Search models"
            value={draftQuery}
            onChange={(event) => setDraftQuery(event.target.value)}
            className="h-8 w-64 rounded-sm border border-border-1 bg-bg-panel pl-8 pr-2 text-sm max-md:min-h-11 text-text-1 outline-none transition-colors duration-150 ease-standard placeholder:text-text-3 hover:border-border-2 focus-visible:border-accent"
          />
        </div>
        <FacetFilter
          label="Provider"
          options={providers}
          selected={facetValues(search.provider)}
          onChange={(values) => setSearch({ provider: joinFacet(values) })}
        />
        <FacetFilter
          label="Author"
          options={authors}
          selected={facetValues(search.author)}
          onChange={(values) => setSearch({ author: joinFacet(values) })}
        />
        {tags.length > 0 && (
          <FacetFilter
            label="Tag"
            options={tags}
            selected={facetValues(search.tag)}
            onChange={(values) => setSearch({ tag: joinFacet(values) })}
          />
        )}
        <FacetFilter
          label="Input"
          searchable={false}
          options={MODALITIES.map((modality) => ({ value: modality, label: modality }))}
          selected={facetValues(search.modality)}
          onChange={(values) => setSearch({ modality: joinFacet(values) })}
        />
        <FacetFilter
          label="Output"
          searchable={false}
          options={OUTPUT_MODALITIES.map((modality) => ({
            value: modality,
            label: modality,
          }))}
          selected={facetValues(search.output)}
          onChange={(values) => setSearch({ output: joinFacet(values) })}
        />
        {operations.length > 0 && (
          <FacetFilter
            label="Operation"
            searchable={false}
            options={operations}
            selected={facetValues(search.operation)}
            onChange={(values) => setSearch({ operation: joinFacet(values) })}
          />
        )}
        <FacetFilter
          label="Capability"
          searchable={false}
          options={CAPABILITIES.map((capability) => ({
            value: capability,
            label: capability === "structured_outputs" ? "structured outputs" : capability,
          }))}
          selected={facetValues(search.capability)}
          onChange={(values) => setSearch({ capability: joinFacet(values) })}
        />
        <span className="ml-auto text-xs tabular-nums text-text-3">
          {/* A count stands for a read that answered: a failed read
              states no "0 of 0". */}
          {models.isPending
            ? "loading…"
            : models.data && `${formatCount(filtered.length)} of ${formatCount(all.length)} models`}
        </span>
      </div>
      {models.error ? (
        models.error instanceof ApiError && models.error.needsKey ? (
          <p className="text-base text-text-3">{accessMessage(models.error, "models:read")}</p>
        ) : (
          <QueryError what="models" error={models.error} onRetry={() => void models.refetch()} />
        )
      ) : models.isPending ? (
        <TableSkeleton columns={6} rows={10} />
      ) : filtered.length === 0 ? (
        <Empty
          icon={SearchX}
          action={
            <Button
              type="button"
              variant="outline"
              onClick={() =>
                setSearch({
                  q: undefined,
                  provider: undefined,
                  author: undefined,
                  tag: undefined,
                  modality: undefined,
                  output: undefined,
                  capability: undefined,
                  operation: undefined,
                })
              }
            >
              Clear filters
            </Button>
          }
        >
          No models match these filters.
        </Empty>
      ) : (
        <ModelsTable models={filtered} />
      )}
    </div>
  );
}

