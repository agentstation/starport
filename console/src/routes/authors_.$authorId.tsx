import { useQuery } from "@tanstack/react-query";
import { createFileRoute, Link, notFound } from "@tanstack/react-router";
import { useMemo } from "react";

import { authorLabel, AuthorLinks } from "@/components/authors/AuthorCard";
import { PageHeader } from "@/components/shell/PageHeader";
import { EntityLogo } from "@/components/catalog/EntityLogo";
import { offeringAvailability } from "@/components/models/ModelDetail";
import { BackLink } from "@/components/ui/BackLink";
import { DataTable, dataColumns, type DataColumn } from "@/components/ui/DataTable";
import { MiddleTruncate } from "@/components/ui/MiddleTruncate";
import { QueryError } from "@/components/ui/QueryError";
import { DetailSkeleton } from "@/components/ui/skeleton";
import { ApiError, type Model } from "@/lib/api";
import { queries, settle } from "@/lib/queries";
import { formatContext } from "@/lib/format";
import { useGatewayAccess } from "@/lib/useGatewayAccess";

export const Route = createFileRoute("/authors_/$authorId")({
  // The gateway answers an unknown author with a 404, which is the one
  // failure this loader turns into a not-found page. The reads start
  // together, so a gateway that does not answer costs one read bound and
  // not two.
  loader: async ({ context, params }) => {
    const rest = settle(
      context.queryClient.ensureQueryData(queries.models()),
      context.queryClient.ensureQueryData(queries.providerStatus()),
    );
    try {
      await context.queryClient.ensureQueryData(queries.author(params.authorId));
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) throw notFound();
    }
    await rest;
  },
  component: AuthorDetailPage,
});

// AuthorModelRow is one catalog model of the author. A model the author
// lists that this snapshot does not hold keeps its row, without a link.
type AuthorModelRow = {
  id: string;
  model: Model | undefined;
  total: number;
  available: number;
};

const authorModelColumn = dataColumns<AuthorModelRow>();

// The model ID leads; a narrow screen drops availability, then context.
const AUTHOR_MODEL_COLUMNS: DataColumn<AuthorModelRow>[] = authorModelColumn.columns([
  authorModelColumn.accessor((row) => row.id, {
    id: "model",
    header: "Model",
    sortFn: "alphanumeric",
    size: 280,
    minSize: 160,
    meta: { flex: true },
    cell: ({ row }) => {
      const { id, model } = row.original;
      if (!model) {
        return (
          <span className="flex min-w-0 text-text-3">
            <MiddleTruncate value={id} tail={8} />
          </span>
        );
      }
      return (
        <Link
          to="/models/$modelId"
          params={{ modelId: id }}
          className="flex min-w-0 items-center gap-2 text-text-1 transition-colors duration-150 ease-standard hover:text-accent-link max-md:-my-2.5 max-md:min-h-11"
        >
          <MiddleTruncate value={id} tail={8} />
          {model.name && model.name !== id && (
            <span className="hidden min-w-0 truncate text-xs text-text-3 @4xl:inline">
              {model.name}
            </span>
          )}
        </Link>
      );
    },
  }),
  authorModelColumn.accessor((row) => row.model?.context_length ?? -1, {
    id: "context",
    header: "Context",
    sortFn: "basic",
    size: 110,
    meta: { align: "end", priority: 1 },
    cell: ({ row }) =>
      row.original.model ? (
        <span className="font-mono text-xs tabular-nums text-text-2">
          {formatContext(row.original.model.context_length)}
        </span>
      ) : null,
  }),
  authorModelColumn.accessor((row) => row.available, {
    id: "availability",
    header: "Availability",
    sortFn: "basic",
    size: 190,
    meta: { align: "end", priority: 2 },
    cell: ({ row }) => {
      const { model, total, available } = row.original;
      let text: string;
      if (!model) text = "Not in this snapshot";
      else if (total === 0) text = "No providers";
      else text = `${available} of ${total} provider${total === 1 ? "" : "s"} available`;
      return <span className="text-xs tabular-nums text-text-3">{text}</span>;
    },
  }),
]);

function AuthorDetailPage() {
  const { authorId } = Route.useParams();
  const keyUsable = useGatewayAccess();

  const author = useQuery({
    ...queries.author(authorId),
    enabled: keyUsable,
  });
  const models = useQuery({
    ...queries.models(),
    enabled: keyUsable,
  });
  const status = useQuery({
    ...queries.providerStatus(),
    enabled: keyUsable,
  });

  const rows = useMemo<AuthorModelRow[]>(() => {
    const byId = new Map((models.data ?? []).map((model) => [model.id, model]));
    return [...(author.data?.models ?? [])].sort().map((id) => {
      const model = byId.get(id);
      const { total, available } = model
        ? offeringAvailability(model, status.data?.providers)
        : { total: 0, available: 0 };
      return { id, model, total, available };
    });
  }, [author.data, models.data, status.data]);

  if (author.isPending) {
    return <DetailSkeleton />;
  }
  if (author.error) {
    // The loader turns a 404 into the not-found page, so an error here is a
    // failed read, which names itself and offers a retry.
    const missing =
      author.error instanceof ApiError && author.error.status === 404;
    return (
      <div className="flex flex-col gap-4">
        <BackLink to="/authors">Authors</BackLink>
        {missing ? (
          <p className="text-base text-text-3">
            This author is not in the current catalog snapshot.
          </p>
        ) : (
          <QueryError
            what="this author"
            error={author.error}
            onRetry={() => void author.refetch()}
          />
        )}
      </div>
    );
  }

  const record = author.data;

  return (
    <div className="flex flex-col gap-5">
      <BackLink to="/authors">Authors</BackLink>

      <PageHeader
        leading={
          <EntityLogo
            kind="authors"
            id={record.id}
            name={authorLabel(record)}
            size={40}
            hasMark={record.has_logo}
          />
        }
        title={authorLabel(record)}
        meta={
          <>
            <span className="font-mono text-xs text-text-3">{record.id}</span>
            {record.headquarters && (
              <span className="text-xs text-text-3">{record.headquarters}</span>
            )}
          </>
        }
      >
        {record.description && (
          <p className="mt-2 max-w-prose text-sm text-text-3">
            {record.description}
          </p>
        )}
        <div className="mt-2.5 flex flex-wrap items-center gap-4">
          <AuthorLinks author={record} />
        </div>
      </PageHeader>

      <section className="flex flex-col gap-2">
        <div className="flex items-center justify-between gap-3">
          <h2 className="text-sm font-medium text-text-2">
            Models · {rows.length}
          </h2>
          <Link
            to="/models"
            search={{ author: record.id }}
            className="inline-flex items-center text-xs text-accent-link transition-colors duration-150 ease-standard hover:underline max-md:min-h-11"
          >
            Browse in the models list
          </Link>
        </div>
        {rows.length === 0 ? (
          <p className="text-sm text-text-3">
            No models from this author in the current catalog snapshot.
          </p>
        ) : (
          <DataTable
            aria-label={`Models by ${authorLabel(record)}`}
            columns={AUTHOR_MODEL_COLUMNS}
            data={rows}
            getRowId={(row) => row.id}
            rowTestId="author-model-row"
          />
        )}
      </section>
    </div>
  );
}
