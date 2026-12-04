import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import type { ReactNode } from "react";

import { IdentityRequired } from "@/components/members/IdentityRequired";
import {
  identityMissing,
  loadRoster,
  rosterEnabled,
} from "@/components/members/identitySetup";
import { MemberDetailPanel } from "@/components/members/MemberDetailPanel";
import { PageHeader } from "@/components/shell/PageHeader";
import { RowAction } from "@/components/ui/Form";
import { TableSkeleton } from "@/components/ui/skeleton";
import { RelativeTime } from "@/components/ui/RelativeTime";
import { QueryError } from "@/components/ui/QueryError";
import { accessMessage, ApiError } from "@/lib/api";
import { queries } from "@/lib/queries";
import { optionalString } from "@/lib/search";
import { useGatewayAccess } from "@/lib/useGatewayAccess";

// A member is a user the identity provider resolved for this gateway. The
// console never invents one — people arrive through the identity grant — so
// this page reads and governs: who is here, and which accounts each member
// reaches, directly or through a team.

// The open member lives in the address, so a reload or a shared link lands
// on the same panel.
type MembersSearch = { selected?: string };

export const Route = createFileRoute("/members")({
  component: MembersPage,
  loader: ({ context }) =>
    loadRoster(context.queryClient, () =>
      context.queryClient.ensureQueryData(queries.members()),
    ),
  validateSearch: (search: Record<string, unknown>): MembersSearch => ({
    selected: optionalString(search.selected),
  }),
});

function MembersPage() {
  const access = useGatewayAccess();
  const { selected } = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const setSelected = (memberId: string | null) =>
    void navigate({ search: { selected: memberId ?? undefined }, replace: true });

  const providers = useQuery({ ...queries.identityProviders(), enabled: access });
  // With no identity provider the gateway refuses the roster outright, so
  // the page reads as the setup it needs and asks for the roster only once
  // a provider answers.
  const members = useQuery({
    ...queries.members(),
    enabled: access && rosterEnabled(providers.data),
  });
  const identityOff = identityMissing(providers.data, members.error);

  const rows = members.data ?? [];

  let body: ReactNode;
  if (identityOff) {
    body = <IdentityRequired noun="members" />;
  } else if (providers.error) {
    body = (
      <QueryError
        what="the identity settings"
        error={providers.error}
        onRetry={() => void providers.refetch()}
      />
    );
  } else if (members.error) {
    body =
      members.error instanceof ApiError && members.error.needsKey ? (
        <p className="text-base text-text-3">{accessMessage(members.error, "admin")}</p>
      ) : (
        <QueryError what="members" error={members.error} onRetry={() => void members.refetch()} />
      );
  } else if (members.isPending) {
    body = <TableSkeleton columns={6} />;
  } else if (rows.length === 0) {
    body = (
      <p className="text-base text-text-3">
        Nobody is here yet. Members appear when an identity provider resolves
        them for this gateway.
      </p>
    );
  } else {
    body = (
      <div className="overflow-x-auto rounded-md border border-border-1 bg-bg-panel">
        <table className="w-full border-collapse text-sm">
          <thead>
            <tr className="border-b border-border-1 text-left text-xs font-medium text-text-3">
              <th className="px-4 py-2.5">Subject</th>
              <th className="px-4 py-2.5">Name</th>
              <th className="px-4 py-2.5">Email</th>
              <th className="px-4 py-2.5">Role</th>
              <th className="px-4 py-2.5">Resolved</th>
              <th className="px-4 py-2.5" />
            </tr>
          </thead>
          <tbody>
            {rows.map((member) => (
              <tr
                key={member.id}
                data-testid="member-row"
                className="border-b border-border-1 last:border-0"
              >
                <td className="px-4 py-2">
                  <button
                    type="button"
                    onClick={() => setSelected(member.id)}
                    className="font-mono text-xs text-accent-link transition-colors duration-150 ease-standard hover:underline"
                  >
                    {member.subject}
                  </button>
                </td>
                <td className="px-4 py-2 text-text-2">
                  {member.display_name || "—"}
                </td>
                <td className="px-4 py-2 text-text-2">{member.email || "—"}</td>
                <td className="px-4 py-2 text-text-2" data-testid="member-role-cell">
                  {member.role ?? "member"}
                  {member.role_source === "mapping" && (
                    <span className="text-xs text-text-3"> · mapped</span>
                  )}
                </td>
                <td className="px-4 py-2 text-xs text-text-3">
                  <RelativeTime iso={member.created_at} />
                </td>
                <td className="px-4 py-2">
                  <div className="flex items-center justify-end">
                    <RowAction onClick={() => setSelected(member.id)}>
                      open
                    </RowAction>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  }

  const open = rows.find((member) => member.id === selected);

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Members"
        description="The users an identity provider resolved for this gateway. Open one to set the role or grant an account directly, or grant through a team."
      />
      {body}
      {open && (
        <MemberDetailPanel key={open.id} member={open} onClose={() => setSelected(null)} />
      )}
    </div>
  );
}
