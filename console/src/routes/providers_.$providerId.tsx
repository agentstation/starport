import { useQuery } from "@tanstack/react-query";
import { createFileRoute, Link, notFound } from "@tanstack/react-router";
import { Activity, BookOpen, Globe } from "lucide-react";

import { PageHeader } from "@/components/shell/PageHeader";
import { EntityLogo } from "@/components/catalog/EntityLogo";
import { ExternalLink } from "@/components/ui/ExternalLink";
import { ServedCredentialPanel } from "@/components/credentials/ServedCredentialPanel";
import {
  availableOfferings,
  HealthBadge,
  NOT_CHECKED_HEALTH,
  providerHealth,
} from "@/components/providers/ProviderCard";
import { credentialExists } from "@/components/providers/OfferingState";
import { ProviderCredentialCard } from "@/components/credentials/ProviderCredentialCard";
import { IncidentLog } from "@/components/providers/IncidentLog";
import { DetailSkeleton } from "@/components/ui/skeleton";
import { BackLink } from "@/components/ui/BackLink";
import { QueryError } from "@/components/ui/QueryError";
import {
  HealthPanel,
  OfferingsTable,
  PolicySummary,
} from "@/components/providers/ProviderDetail";
import { RelativeTime } from "@/components/ui/RelativeTime";
import { queries, settle } from "@/lib/queries";
import { formatCount, providerLabel } from "@/lib/format";
import { ApiError } from "@/lib/api";
import { useGatewayAccess } from "@/lib/useGatewayAccess";

export const Route = createFileRoute("/providers_/$providerId")({
  // A provider is known to the catalog or to the runtime. Only when both
  // answered and neither names it is the address a not-found page.
  // The three reads start together, so a gateway that does not answer
  // costs one read bound and not two. The health panel's activity read
  // starts here too and is not awaited. Its window is set here, once per
  // load, and the page reads the same window, so the page meets the read
  // under way and refetches keep comparable bounds.
  loader: async ({ context, params }) => {
    const sinceISO = new Date(Date.now() - 60 * 60 * 1000).toISOString();
    void context.queryClient.prefetchQuery(queries.providerActivity(params.providerId, sinceISO));
    const incidents = settle(
      context.queryClient.ensureQueryData(queries.providerIncidents(params.providerId)),
    );
    const [catalog, status] = await Promise.all([
      context.queryClient.ensureQueryData(queries.providerCatalog()).catch(() => undefined),
      context.queryClient.ensureQueryData(queries.providerStatus()).catch(() => undefined),
    ]);
    await incidents;
    const known =
      catalog?.some((entry) => entry.id === params.providerId) ||
      status?.providers?.some((entry) => entry.provider_id === params.providerId);
    if (catalog && status && !known) throw notFound();
    return { sinceISO };
  },
  component: ProviderDetailPage,
});

function ProviderDetailPage() {
  const { providerId } = Route.useParams();
  const keyUsable = useGatewayAccess();

  // Each read narrows to the one provider this page is about.
  const catalog = useQuery({
    ...queries.providerCatalog(),
    enabled: keyUsable,
    select: (entries) => entries.find((candidate) => candidate.id === providerId) ?? null,
  });
  const status = useQuery({
    ...queries.providerStatus(),
    enabled: keyUsable,
    select: (report) =>
      report.providers?.find((candidate) => candidate.provider_id === providerId) ?? null,
  });

  // The loader set the health window. Admin keys read the cross-key log;
  // other keys fall back to their own activity; a locked log leaves the
  // panel on circuit state.
  const { sinceISO } = Route.useLoaderData();
  const activity = useQuery({
    ...queries.providerActivity(providerId, sinceISO),
    enabled: keyUsable,
  });

  const incidents = useQuery({
    ...queries.providerIncidents(providerId),
    enabled: keyUsable,
  });

  // The provider credential card reads the same list under the same key and
  // renders only beside a runtime status, so this adds no request.
  const shared = useQuery({
    ...queries.sharedCredentials(providerId),
    enabled: keyUsable && Boolean(status.data),
  });

  const entry = catalog.data ?? undefined;
  const runtime = status.data ?? undefined;
  const offerings = runtime?.offerings ?? [];
  const available = availableOfferings(offerings);
  const name = providerLabel(providerId, entry?.name);
  // The runtime status reports the environment credential alone; the shared
  // plane is its own read. Only when both answered and neither holds a
  // credential did no request test a circuit. An unread shared plane claims
  // nothing either way.
  const checked =
    credentialExists(runtime?.operator_credential) ||
    !shared.isSuccess ||
    shared.data.length > 0;
  const health = runtime && (checked ? providerHealth(runtime) : NOT_CHECKED_HEALTH);
  // A read that failed for a reason other than a missing key is a failure
  // to show, never an absence.
  const failed = (error: unknown) =>
    Boolean(error) && !(error instanceof ApiError && error.needsKey);

  if (catalog.isPending && !entry) {
    return <DetailSkeleton />;
  }

  return (
    <div className="flex flex-col gap-5">
      <BackLink to="/providers">Providers</BackLink>

      <PageHeader
        leading={<EntityLogo kind="providers" id={providerId} name={name} size={40} />}
        title={name}
        meta={<span className="shrink-0 font-mono text-xs text-text-3">{providerId}</span>}
        aside={health && <HealthBadge health={health} />}
      >
        {entry?.description && (
          <p className="mt-1 max-w-prose text-sm text-text-3">
            {entry.description}
          </p>
        )}
      </PageHeader>

      {runtime?.incident && (
        <p data-testid="provider-incident" className="text-sm text-warning">
          {runtime.incident.description ||
            "The provider reports a service incident."}
          {runtime.incident.checked_at && (
            <>
              {" · checked "}
              <RelativeTime iso={runtime.incident.checked_at} />
            </>
          )}
        </p>
      )}

      <div className="flex flex-wrap items-center gap-4 text-sm text-text-2">
        {runtime && (
          <span className="tabular-nums">
            {checked
              ? `${formatCount(available)} of ${formatCount(offerings.length)} models available`
              : `${formatCount(offerings.length)} models, not checked`}
          </span>
        )}
        <Link
          to="/models"
          search={{ provider: providerId }}
          className="inline-flex items-center text-accent-link transition-colors duration-150 ease-standard hover:underline max-md:min-h-11"
        >
          Browse models
        </Link>
        {entry?.url && (
          <ExternalLink
            href={entry.url}
            icon={Globe}
            className="max-md:min-h-11"
          >
            Website
          </ExternalLink>
        )}
        {entry?.docs_url && (
          <ExternalLink
            href={entry.docs_url}
            icon={BookOpen}
            className="max-md:min-h-11"
          >
            Documentation
          </ExternalLink>
        )}
        {entry?.status_page_url && (
          <ExternalLink
            href={entry.status_page_url}
            icon={Activity}
            className="max-md:min-h-11"
          >
            Status
          </ExternalLink>
        )}
      </div>

      {runtime && (
        <>
          <div className="grid items-start gap-4 @4xl:grid-cols-3">
            <div className="@4xl:col-span-2">
              <ProviderCredentialCard
                providerId={providerId}
                name={name}
                credential={runtime.operator_credential}
                fields={entry?.credential_fields ?? []}
              />
            </div>
            {activity.isError ? (
              <QueryError
                what="the last hour of activity"
                error={activity.error}
                onRetry={() => void activity.refetch()}
              />
            ) : (
              <ServedCredentialPanel records={activity.data?.data} />
            )}
          </div>
          <HealthPanel
            offerings={offerings}
            records={activity.data?.data}
            activityFailed={activity.isError}
            health={health}
            checked={checked}
          />
          <IncidentLog
            name={name}
            statusPageUrl={entry?.status_page_url}
            report={incidents.data}
            failed={incidents.isError}
          />
        </>
      )}

      {failed(status.error) && (
        <QueryError
          what="the provider status"
          error={status.error}
          onRetry={() => void status.refetch()}
        />
      )}

      {runtime && (
        <OfferingsTable providerId={providerId} offerings={offerings} checked={checked} />
      )}

      <PolicySummary entry={entry} />

      {failed(catalog.error) && (
        <QueryError
          what="the provider catalog"
          error={catalog.error}
          onRetry={() => void catalog.refetch()}
        />
      )}

      {!entry && catalog.isSuccess && (
        <p className="text-base text-text-3">
          This provider is not in the current catalog snapshot.
        </p>
      )}
    </div>
  );
}
