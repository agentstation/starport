import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { useState } from "react";

import { ConfirmDialog, reasonOf } from "@/components/ui/ConfirmDialog";
import { Field, PrimaryButton, RowAction } from "@/components/ui/Form";
import { Select } from "@/components/ui/Select";
import { Sheet, SheetBody, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { RelativeTime } from "@/components/ui/RelativeTime";
import {
  createAccountGrant,
  deleteAccountGrant,
  sessionIdentity,
  setMemberRole,
  type Member,
  type MemberRole,
} from "@/lib/api";
import { queries } from "@/lib/queries";
import { announce, report } from "@/lib/mutations";
import { useAdminReadOnly } from "@/lib/useGatewayAccess";

// MemberDetailPanel is the operator's view of one member: who the identity
// provider resolved, which accounts this member holds directly, and which
// accounts are reachable once every team grant folds in. The direct grants
// are editable here; the reachable list is the gateway's computed answer and
// is read-only on purpose — the way to change it is to change a grant.
//
// The role is editable here too, unless the operator's identity-provider
// mapping owns it: the gateway refuses that change, because the member's
// next authentication would put the mapped role back. An auditor reads the
// panel and sees no edit control at all.

const ROLES: { value: MemberRole; label: string }[] = [
  { value: "member", label: "Member: the granted accounts" },
  { value: "auditor", label: "Auditor: also reads the admin pages" },
  { value: "admin", label: "Admin: also changes the deployment" },
];

export function MemberDetailPanel({
  member,
  onClose,
}: {
  member: Member;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const readOnly = useAdminReadOnly();
  const [draftAccount, setDraftAccount] = useState("");
  const role = member.role ?? "member";
  const mapped = member.role_source === "mapping";
  const [draftRole, setDraftRole] = useState<MemberRole>(role);

  // A role change reaches the member's open sessions on their next request.
  // The members list and this browser's own admin answer both reread, since
  // an admin can change their own role.
  const changeRole = useMutation({
    mutationFn: (next: MemberRole) => setMemberRole(member.id, next),
    onSuccess: () => announce("Role updated"),
    onError: (error) =>
      report(`Role change failed: ${error instanceof Error ? error.message : error}`),
    onSettled: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queries.members().queryKey }),
        queryClient.invalidateQueries({ queryKey: queries.adminAccess(sessionIdentity()).queryKey }),
      ]);
    },
  });

  const grants = useQuery({
    ...queries.memberGrants(member.id),
  });
  const reachable = useQuery({
    ...queries.reachableAccounts(member.id),
  });
  const accounts = useQuery({
    ...queries.accounts(),
  });

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queries.memberGrants(member.id).queryKey }),
      queryClient.invalidateQueries({
        queryKey: queries.reachableAccounts(member.id).queryKey,
      }),
    ]);
  };

  const grant = useMutation({
    mutationFn: (accountId: string) =>
      createAccountGrant({ account_id: accountId, user_id: member.id }),
    onSuccess: async () => {
      setDraftAccount("");
      await refresh();
    },
    onError: (error) =>
      report(`Grant failed: ${error instanceof Error ? error.message : error}`),
  });

  // A removal opens a dialog first. The write travels only from there, and
  // a refusal stays in the dialog's error slot until the operator closes it.
  const [revoking, setRevoking] = useState<string | null>(null);
  const revoke = useMutation({
    mutationFn: (accountId: string) =>
      deleteAccountGrant({ account_id: accountId, user_id: member.id }),
    onSuccess: async () => {
      setRevoking(null);
      await refresh();
    },
  });

  const granted = new Set((grants.data ?? []).map((row) => row.account_id));
  const grantable = (accounts.data ?? []).filter(
    (account) => !granted.has(account.id),
  );

  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <SheetContent>
        <SheetHeader>
          <SheetTitle>{member.display_name || member.subject}</SheetTitle>
        </SheetHeader>
        <SheetBody>
          <div className="flex flex-col gap-5">
            <div className="flex flex-col gap-1">
              <span className="text-xs font-medium text-text-2">Subject</span>
              <span className="font-mono text-sm text-text-1">
                {member.subject}
              </span>
              {member.email && (
                <span className="text-sm text-text-2">{member.email}</span>
              )}
              <span className="text-xs text-text-3">
                resolved <RelativeTime iso={member.created_at} />
              </span>
            </div>

            <div className="flex flex-col gap-1.5" data-testid="member-role">
              {readOnly ? (
                <>
                  <span className="text-xs font-medium text-text-2">Role</span>
                  <span className="text-sm text-text-1">{role}</span>
                </>
              ) : (
                <div className="flex items-end gap-2">
                  <Field
                    label="Role"
                    hint={
                      mapped
                        ? "The identity-provider role mapping manages this role. Change the STARPORT_IDENTITY_ROLES_* settings instead."
                        : "Open sessions take a new role from their next request."
                    }
                  >
                    <Select
                      value={draftRole}
                      onChange={(event) => setDraftRole(event.target.value as MemberRole)}
                      disabled={mapped}
                      aria-label="Member role"
                    >
                      {ROLES.map((option) => (
                        <option key={option.value} value={option.value}>
                          {option.label}
                        </option>
                      ))}
                    </Select>
                  </Field>
                  {!mapped && (
                    <PrimaryButton
                      onClick={() => changeRole.mutate(draftRole)}
                      disabled={draftRole === role || changeRole.isPending}
                    >
                      Save role
                    </PrimaryButton>
                  )}
                </div>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-text-2">Direct grants</span>
              {grants.data?.length === 0 && (
                <span className="text-sm text-text-3">
                  No account is granted to this member directly.
                </span>
              )}
              <ul className="flex flex-col gap-1">
                {(grants.data ?? []).map((row) => (
                  <li
                    key={row.account_id}
                    data-testid="member-grant-row"
                    className="flex items-center justify-between gap-2 rounded-sm border border-border-1 bg-bg-panel px-3 py-2 text-sm"
                  >
                    <span className="truncate font-mono text-xs text-text-1">
                      {row.account_id}
                    </span>
                    {!readOnly && (
                      <RowAction
                        onClick={() => setRevoking(row.account_id)}
                        aria-label={`Remove the ${row.account_id} grant`}
                      >
                        remove
                      </RowAction>
                    )}
                  </li>
                ))}
              </ul>
              {!readOnly && (
                <div className="flex items-end gap-2">
                  <Field label="Grant an account">
                    <Select
                      value={draftAccount}
                      onChange={(event) => setDraftAccount(event.target.value)}
                      aria-label="Account to grant"
                    >
                      <option value="">Choose an account…</option>
                      {grantable.map((account) => (
                        <option key={account.id} value={account.id}>
                          {account.name || account.id}
                        </option>
                      ))}
                    </Select>
                  </Field>
                  <PrimaryButton
                    onClick={() => draftAccount && grant.mutate(draftAccount)}
                    disabled={!draftAccount || grant.isPending}
                  >
                    <Plus className="size-4" />
                    Grant
                  </PrimaryButton>
                </div>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-text-2">
                Reachable accounts
              </span>
              {reachable.data?.length === 0 && (
                <span className="text-sm text-text-3">
                  This member reaches no account yet.
                </span>
              )}
              <ul className="flex flex-col gap-1">
                {(reachable.data ?? []).map((accountId) => (
                  <li
                    key={accountId}
                    data-testid="reachable-account-row"
                    className="rounded-sm border border-border-1 bg-bg-panel px-3 py-2 font-mono text-xs text-text-1"
                  >
                    {accountId}
                  </li>
                ))}
              </ul>
              <span className="text-xs text-text-3">
                Direct grants folded with the grants of every team this member is
                on — the same answer the gateway resolves for this member's
                session.
              </span>
            </div>
          </div>
        </SheetBody>
      </SheetContent>
      {revoking !== null && (
        <ConfirmDialog
          title="Remove grant"
          action="Remove grant"
          error={revoke.error ? `Remove failed: ${reasonOf(revoke.error)}` : ""}
          pending={revoke.isPending}
          onConfirm={() => revoke.mutate(revoking)}
          onClose={() => {
            revoke.reset();
            setRevoking(null);
          }}
        >
          <p>
            Remove the <strong className="text-text-1">{revoking}</strong> grant
            from{" "}
            <strong className="text-text-1">
              {member.display_name || member.email || member.id}
            </strong>
            ? They reach {revoking} only through a team grant from the next
            request on.
          </p>
        </ConfirmDialog>
      )}
    </Sheet>
  );
}
