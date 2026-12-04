import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";

import { IdentityRequired } from "@/components/members/IdentityRequired";
import {
  identityMissing,
  loadRoster,
  rosterEnabled,
} from "@/components/members/identitySetup";
import { DeleteTeamModal } from "@/components/teams/DeleteTeamModal";
import { TeamDetailPanel } from "@/components/teams/TeamDetailPanel";
import { INPUT_CLASS, PrimaryButton, RowAction } from "@/components/ui/Form";
import { TableSkeleton } from "@/components/ui/skeleton";
import { RelativeTime } from "@/components/ui/RelativeTime";
import { IconButton } from "@/components/ui/IconButton";
import { QueryError } from "@/components/ui/QueryError";
import { PageHeader } from "@/components/shell/PageHeader";
import {
  accessMessage,
  ApiError,
  createTeam,
  type Team,
} from "@/lib/api";
import { queries } from "@/lib/queries";
import { optionalString } from "@/lib/search";
import { formatNanoUSD } from "@/lib/format";
import { useAdminReadOnly, useGatewayAccess } from "@/lib/useGatewayAccess";
import { announce, report } from "@/lib/mutations";

// A team is the operator's grouping lever: grant an account to a team once
// and everyone on the roster reaches it, including whoever joins later.

// The open team lives in the address, so a reload or a shared link lands
// on the same panel.
type TeamsSearch = { selected?: string };

export const Route = createFileRoute("/teams")({
  component: TeamsPage,
  loader: ({ context }) =>
    loadRoster(context.queryClient, () =>
      context.queryClient.ensureQueryData(queries.teams()),
    ),
  validateSearch: (search: Record<string, unknown>): TeamsSearch => ({
    selected: optionalString(search.selected),
  }),
});

function TeamsPage() {
  const access = useGatewayAccess();
  const readOnly = useAdminReadOnly();
  const queryClient = useQueryClient();
  const { selected } = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const setSelected = (teamId: string | null) =>
    void navigate({ search: { selected: teamId ?? undefined }, replace: true });
  const [draftName, setDraftName] = useState("");

  const providers = useQuery({ ...queries.identityProviders(), enabled: access });
  // With no identity provider nobody can join a team and the gateway refuses
  // the roster outright, so the page reads as the setup it needs and asks
  // for the roster only once a provider answers.
  const teams = useQuery({
    ...queries.teams(),
    enabled: access && rosterEnabled(providers.data),
  });
  const identityOff = identityMissing(providers.data, teams.error);

  const create = useMutation({
    mutationFn: (name: string) => createTeam(name),
    onSuccess: async (team) => {
      setDraftName("");
      announce(`Team ${team.name} created`);
      await queryClient.invalidateQueries({ queryKey: queries.teams().queryKey });
      setSelected(team.id);
    },
    onError: (error) =>
      report(`Create failed: ${error instanceof Error ? error.message : error}`),
  });

  // A delete opens a dialog first; the write travels only from there.
  const [deleting, setDeleting] = useState<Team | null>(null);

  const rows = teams.data ?? [];

  let body: ReactNode;
  if (identityOff) {
    body = <IdentityRequired noun="teams" />;
  } else if (providers.error) {
    body = (
      <QueryError
        what="the identity settings"
        error={providers.error}
        onRetry={() => void providers.refetch()}
      />
    );
  } else if (teams.error) {
    body =
      teams.error instanceof ApiError && teams.error.needsKey ? (
        <p className="text-base text-text-3">{accessMessage(teams.error, "admin")}</p>
      ) : (
        <QueryError what="teams" error={teams.error} onRetry={() => void teams.refetch()} />
      );
  } else if (teams.isPending) {
    body = <TableSkeleton columns={4} />;
  } else if (rows.length === 0) {
    body = (
      <p className="text-base text-text-3">
        No team yet. Name one above to grant accounts to a group instead of one
        member at a time.
      </p>
    );
  } else {
    body = (
      <div className="overflow-x-auto rounded-md border border-border-1 bg-bg-panel">
        <table className="w-full border-collapse text-sm">
          <thead>
            <tr className="border-b border-border-1 text-left text-xs font-medium text-text-3">
              <th scope="col" className="px-4 py-2.5">Team</th>
              <th scope="col" className="px-4 py-2.5 text-right">Spend budget</th>
              <th scope="col" className="px-4 py-2.5">Created</th>
              <th scope="col" className="px-4 py-2.5" />
            </tr>
          </thead>
          <tbody>
            {rows.map((team) => (
              <tr
                key={team.id}
                data-testid="team-row"
                className="border-b border-border-1 last:border-0"
              >
                <td className="px-4 py-2.5">
                  <button
                    type="button"
                    onClick={() => setSelected(team.id)}
                    className="text-sm text-accent-link transition-colors duration-150 ease-standard hover:underline"
                  >
                    {team.name}
                  </button>
                </td>
                <td className="px-4 py-2.5 text-right tabular-nums text-xs text-text-3">
                  {team.budget
                    ? `${formatNanoUSD(team.budget.limit)} / ${team.budget.interval}`
                    : "—"}
                </td>
                <td className="px-4 py-2.5 text-xs text-text-3">
                  <RelativeTime iso={team.created_at} />
                </td>
                <td className="px-4 py-2.5">
                  <div className="flex items-center justify-end gap-1">
                    <RowAction onClick={() => setSelected(team.id)}>
                      open
                    </RowAction>
                    {!readOnly && (
                      <IconButton
                        onClick={() => setDeleting(team)}
                        label={`Delete the ${team.name} team`}
                        variant="destructive"
                      >
                        <Trash2 className="size-3.5" />
                      </IconButton>
                    )}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  }

  const open = rows.find((team) => team.id === selected);

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Teams"
        description="Grant an account to a team once and everyone on its roster reaches it, including whoever joins later."
        actions={
          !identityOff && !readOnly && (
            <div className="flex items-center gap-2">
              <input
                value={draftName}
                onChange={(event) => setDraftName(event.target.value)}
                placeholder="Team name"
                aria-label="Team name"
                className={INPUT_CLASS}
              />
              <PrimaryButton
                onClick={() => draftName.trim() && create.mutate(draftName.trim())}
                disabled={!draftName.trim() || create.isPending}
              >
                <Plus className="size-4" />
                New team
              </PrimaryButton>
            </div>
          )
        }
      />
      {body}
      {open && <TeamDetailPanel team={open} onClose={() => setSelected(null)} />}
      {deleting && (
        <DeleteTeamModal
          team={deleting}
          onClose={() => setDeleting(null)}
          onDeleted={async () => {
            const teamId = deleting.id;
            setDeleting(null);
            announce("Team deleted");
            if (selected === teamId) setSelected(null);
            await queryClient.invalidateQueries({ queryKey: queries.teams().queryKey });
          }}
        />
      )}
    </div>
  );
}
