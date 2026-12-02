import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import { Gate } from "@/components/settings/Deployment";
import { Section } from "@/components/settings/Section";
import { ConfirmDialog, reasonOf } from "@/components/ui/ConfirmDialog";
import { CopyButton } from "@/components/ui/CopyButton";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { GhostButton, PrimaryButton } from "@/components/ui/Form";
import { RelativeTime } from "@/components/ui/RelativeTime";
import { rotateSCIMToken, type IssuedSCIMToken, type SCIMStatus } from "@/lib/api";
import { announce } from "@/lib/mutations";
import { queries } from "@/lib/queries";
import { useAdminReadOnly } from "@/lib/useGatewayAccess";

// Directory provisioning lets Okta or Microsoft Entra ID create, change, and
// remove members and teams over SCIM 2.0. The directory presents one token
// that reaches the SCIM routes and nothing else.
export function ProvisioningSection() {
  const status = useQuery(queries.scim());
  return (
    <Section
      title="Directory provisioning"
      description="SCIM 2.0 lets an identity directory such as Okta or Microsoft Entra ID add, change, and deactivate members and teams. The directory sends the SCIM token, which reaches the SCIM routes and nothing else."
    >
      <Gate query={status} what="the provisioning state">
        {(data: SCIMStatus) => <ProvisioningState status={data} />}
      </Gate>
    </Section>
  );
}

function ProvisioningState({ status }: { status: SCIMStatus }) {
  const queryClient = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  const [issued, setIssued] = useState<IssuedSCIMToken | null>(null);
  const readOnly = useAdminReadOnly();
  const rotate = useMutation({
    mutationFn: rotateSCIMToken,
    onSuccess: (result) => {
      setConfirming(false);
      setIssued(result);
      announce("SCIM token issued");
      void queryClient.invalidateQueries({ queryKey: queries.scim().queryKey });
    },
  });

  if (!status.configured) {
    return (
      <p className="text-md text-text-3">
        Provisioning is unavailable until an identity provider is configured. SCIM creates members, and
        a member needs an identity provider to reach the console.
      </p>
    );
  }
  const token = status.tokens?.[0];
  const baseURL = status.base_url ?? "";
  return (
    <div className="flex flex-col gap-4">
      <dl className="grid max-w-2xl grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-md">
        <dt className="text-text-3">SCIM base URL</dt>
        <dd className="flex min-w-0 items-center gap-2 text-text-2">
          <span className="break-all font-mono text-base">{baseURL}</span>
          {baseURL && <CopyButton text={baseURL} label="SCIM base URL" />}
        </dd>
        <dt className="text-text-3">Token</dt>
        <dd className="text-text-2" data-testid="scim-token-state">
          {token ? (
            <>
              issued <RelativeTime iso={token.created_at} />
            </>
          ) : (
            "not issued"
          )}
        </dd>
      </dl>
      {/* An auditor reads the token state and issues nothing. */}
      {!readOnly && (
        <div>
          {token ? (
            <GhostButton onClick={() => setConfirming(true)}>Rotate token</GhostButton>
          ) : (
            <PrimaryButton onClick={() => rotate.mutate()} disabled={rotate.isPending}>
              Create token
            </PrimaryButton>
          )}
        </div>
      )}
      {!token && rotate.error && (
        <p className="text-md text-error">Failed to create the token: {reasonOf(rotate.error)}</p>
      )}
      {confirming && (
        <ConfirmDialog
          title="Rotate the SCIM token"
          action="Rotate token"
          pending={rotate.isPending}
          error={rotate.error ? reasonOf(rotate.error) : undefined}
          onConfirm={() => rotate.mutate()}
          onClose={() => {
            setConfirming(false);
            rotate.reset();
          }}
        >
          <p>
            The current token stops working at once. The directory cannot provision until you put the new
            token in its SCIM settings.
          </p>
        </ConfirmDialog>
      )}
      {issued && <SCIMSecretDialog issued={issued} onClose={() => setIssued(null)} />}
    </div>
  );
}

// SCIMSecretDialog shows the new token once, beside the base URL the
// directory needs with it.
function SCIMSecretDialog({ issued, onClose }: { issued: IssuedSCIMToken; onClose: () => void }) {
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Copy the SCIM token now</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <div className="flex flex-col gap-3">
            <p className="text-sm text-text-2">
              This token is shown once. Put it in the directory&apos;s SCIM settings as the bearer token. The
              gateway keeps only a hash.
            </p>
            <div className="flex items-center gap-2 rounded-sm border border-border-1 bg-bg-canvas p-3">
              <code className="min-w-0 flex-1 break-all font-mono text-xs text-text-1">{issued.secret}</code>
              <CopyButton text={issued.secret} label="SCIM token" />
            </div>
            <p className="text-sm text-text-2">
              SCIM base URL <code className="break-all font-mono text-xs text-text-1">{issued.base_url}</code>
            </p>
          </div>
        </DialogBody>
        <DialogFooter>
          <PrimaryButton onClick={onClose}>Done</PrimaryButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
