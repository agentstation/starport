import { useQuery } from "@tanstack/react-query";
import { createFileRoute, Link, notFound } from "@tanstack/react-router";

import { ReadinessNote } from "@/components/chat/Readiness";
import { PageHeader } from "@/components/shell/PageHeader";
import { EntityLogo } from "@/components/catalog/EntityLogo";
import { BackLink } from "@/components/ui/BackLink";
import { CopyButton } from "@/components/ui/CopyButton";
import { MiddleTruncate } from "@/components/ui/MiddleTruncate";
import { Pill } from "@/components/ui/Pill";
import { QueryError } from "@/components/ui/QueryError";
import { DetailSkeleton } from "@/components/ui/skeleton";
import {
  CapabilityChips,
  LineageLinks,
  ModelActions,
  OfferingTable,
} from "@/components/models/ModelDetail";
import { queries, settle } from "@/lib/queries";
import { formatContext } from "@/lib/format";
import { chatReadiness } from "@/lib/modelFilter";
import { useAuthorMarks } from "@/lib/useAuthorMarks";
import { useGatewayAccess } from "@/lib/useGatewayAccess";

export const Route = createFileRoute("/models_/$modelId")({
  // The router carries the id as one encoded segment, so an id with a slash
  // survives the address bar; params.modelId arrives decoded. The catalog
  // snapshot is the whole answer: a model it does not hold is a not-found
  // page rather than a page with an empty body.
  loader: async ({ context, params }) => {
    // The authors list says whether the author's logo exists. The page does
    // not wait for it, but it starts with the page's other reads.
    void context.queryClient.prefetchQuery(queries.authors());
    const [models] = await Promise.all([
      context.queryClient.ensureQueryData(queries.models()).catch(() => undefined),
      settle(context.queryClient.ensureQueryData(queries.providerStatus())),
    ]);
    if (models && !models.some((model) => model.id === params.modelId)) throw notFound();
  },
  component: ModelDetailPage,
});

// ModelId shows the exact catalog ID a request names. A long ID keeps both
// ends visible, and the copy control beside it copies the whole value.
function ModelId({ id }: { id: string }) {
  return (
    <div className="flex min-w-0 items-center gap-1.5 text-xs text-text-3">
      <span className="min-w-0">
        <MiddleTruncate value={id} tail={8} />
      </span>
      <CopyButton text={id} subject="model ID" />
    </div>
  );
}

function ModelDetailPage() {
  const { modelId } = Route.useParams();
  const keyUsable = useGatewayAccess();

  // Each read narrows to the one model this page is about.
  const models = useQuery({
    ...queries.models(),
    enabled: keyUsable,
    select: (records) => records.find((candidate) => candidate.id === modelId) ?? null,
  });
  const status = useQuery({
    ...queries.providerStatus(),
    enabled: keyUsable,
  });
  const authorMark = useAuthorMarks();

  const model = models.data ?? undefined;

  if (models.isPending) {
    return <DetailSkeleton />;
  }
  // A failed read says nothing about the catalog. The page names the
  // failure and offers a retry, and keeps "not in the catalog" for a read
  // that answered without this model.
  if (models.isError) {
    return (
      <div className="flex flex-col gap-4">
        <BackLink to="/models">Models</BackLink>
        <QueryError
          what="this model"
          error={models.error}
          onRetry={() => void models.refetch()}
        />
      </div>
    );
  }
  if (!model) {
    return (
      <div className="flex flex-col gap-4">
        <BackLink to="/models">Models</BackLink>
        <p className="text-base text-text-3">
          This model is not in the current catalog snapshot.
        </p>
      </div>
    );
  }

  const author = model.authors?.[0];
  const name = model.name ?? model.id;
  const readiness = status.isLoading
    ? undefined
    : chatReadiness(model.id, [model], status.data?.providers);

  return (
    <div className="flex flex-col gap-5">
      <BackLink to="/models">Models</BackLink>

      <PageHeader
        leading={
          author && (
            <EntityLogo
              kind="authors"
              id={author.id}
              name={author.name ?? author.id}
              size={40}
              {...authorMark(author.id)}
            />
          )
        }
        title={name}
        meta={
          model.open_weights && <Pill tone="neutral">Open weights</Pill>
        }
        aside={<ModelActions modelId={model.id} readiness={readiness} />}
      >
        <div className="mt-1">
          <ModelId id={model.id} />
        </div>
        {model.description && (
          <p className="mt-2 max-w-prose text-sm text-text-3">
            {model.description}
          </p>
        )}
      </PageHeader>

      {readiness && <ReadinessNote readiness={readiness} />}

      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-text-2">
        <span className="tabular-nums">
          {formatContext(model.context_length)} context
        </span>
        {model.knowledge_cutoff && (
          <span>knowledge cutoff {model.knowledge_cutoff}</span>
        )}
        {(model.authors ?? []).map((entry) => (
          <Link
            key={entry.id}
            to="/authors/$authorId"
            params={{ authorId: entry.id }}
            className="inline-flex items-center text-accent-link transition-colors duration-150 ease-standard hover:underline max-md:min-h-11"
          >
            {entry.name ?? entry.id}
          </Link>
        ))}
        <LineageLinks model={model} />
      </div>

      <CapabilityChips model={model} />

      {(model.tags ?? []).length > 0 && (
        <div
          role="group"
          aria-label="Tags"
          className="flex flex-wrap items-center gap-1.5"
        >
          <span className="w-24 shrink-0 text-xs text-text-3">Tags</span>
          {(model.tags ?? []).map((tag) => (
            <Pill key={tag} tone="neutral">
              {tag}
            </Pill>
          ))}
        </div>
      )}

      <section className="flex flex-col gap-2">
        <h2 className="text-sm font-medium text-text-2">
          Providers
        </h2>
        <OfferingTable
          model={model}
          providers={status.data?.providers}
          generation={status.data?.catalog_generation_id}
        />
      </section>
    </div>
  );
}
