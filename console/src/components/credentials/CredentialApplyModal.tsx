import { useMutation } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";

import {
  CredentialFieldInputs,
  credentialBody,
  hasSecretValue,
} from "@/components/credentials/CredentialFields";
import { GhostButton, PrimaryButton } from "@/components/ui/Form";
import { Dialog, DialogBody, DialogContent, DialogError, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import type { CredentialField } from "@/lib/api";
import { errorText } from "@/lib/mutations";

// CredentialApplyModal is the one flow that stores a provider credential:
// apply, then immediately validate, then say what happened — in the modal,
// before it closes. The validate route checks only that Starport holds the
// stored credential. It does not send the credential to the provider, so the
// text never says that the credential works or that the provider refused it.
// Both the gateway credential and an account's own credential go through this
// flow; the caller supplies the address (which route, which account) and any
// extra pickers as children.

type Outcome = {
  valid: boolean | undefined;
  // The validation error when validation itself could not run. The apply
  // still succeeded, so this renders as uncertainty, never as failure.
  validationError?: string;
};

export function CredentialApplyModal({
  title,
  description,
  fields,
  applyLabel = "Apply credential",
  ready = true,
  children,
  apply,
  validate,
  onClose,
}: {
  title: string;
  description?: string;
  fields: CredentialField[];
  applyLabel?: string;
  // Extra gating from the caller, e.g. an account picker with no account
  // chosen yet. The secret-value gate is owned here.
  ready?: boolean;
  children?: ReactNode;
  apply: (body: {
    credentials: Record<string, string>;
    config?: Record<string, string>;
  }) => Promise<unknown>;
  validate: () => Promise<{ valid?: boolean }>;
  onClose: () => void;
}) {
  const [values, setValues] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [outcome, setOutcome] = useState<Outcome | null>(null);

  // submit applies, then validates. An apply failure stays in the dialog as a
  // form error. A failed check is an outcome: the apply succeeded, and the
  // operator needs to know that Starport did not confirm the stored record.
  const submit = useMutation({
    mutationFn: async (): Promise<Outcome> => {
      await apply(credentialBody(fields, values));
      try {
        const result = await validate();
        return { valid: result?.valid !== false };
      } catch (validationError) {
        return { valid: undefined, validationError: errorText(validationError) };
      }
    },
    onMutate: () => setError(null),
    onSuccess: (result) => setOutcome(result),
    onError: (applyError) => setError(`Apply failed: ${errorText(applyError)}`),
  });

  if (outcome) {
    return (
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open) onClose();
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
          </DialogHeader>
          <DialogBody>
            {outcome.valid === true ? (
              <p className="text-sm text-success">
                Applied and validated — Starport has the stored credential.
                This check does not send the credential to the provider.
              </p>
            ) : outcome.valid === false ? (
              <p className="text-sm text-warning">
                Applied, but validation failed — Starport did not confirm the
                stored credential. Apply the credential again.
              </p>
            ) : (
              <p className="text-sm text-text-2">
                Applied. Validation could not run
                {outcome.validationError ? `: ${outcome.validationError}` : ""}.
              </p>
            )}
          </DialogBody>
          <DialogFooter>
            <PrimaryButton onClick={onClose}>Done</PrimaryButton>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    );
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <div className="flex flex-col gap-3">
            {description && <p className="text-sm text-text-3">{description}</p>}
            {children}
            {fields.length === 0 ? (
              // Until the caller's picker settles the address, an empty field
              // list only means "nothing chosen yet" — say nothing.
              ready && (
                <p className="text-sm text-text-3">
                  This provider declares no credential contract, so there is
                  nothing to apply.
                </p>
              )
            ) : (
              <CredentialFieldInputs
                fields={fields}
                values={values}
                onChange={(id, value) =>
                  setValues((previous) => ({ ...previous, [id]: value }))
                }
              />
            )}
          </div>
        </DialogBody>
        <DialogError>{error}</DialogError>
        <DialogFooter>
          <GhostButton onClick={onClose} disabled={submit.isPending}>
            Cancel
          </GhostButton>
          <PrimaryButton
            onClick={() => submit.mutate()}
            disabled={!ready || !hasSecretValue(fields, values) || submit.isPending}
          >
            {submit.isPending ? "Applying…" : applyLabel}
          </PrimaryButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
