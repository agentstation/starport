package admission

import (
	"context"
	"errors"

	"github.com/agentstation/starport/internal/limits/reservation"
)

// Withdraw releases the hold of an admitted attempt whose provider call did not
// start. Call it only when it is certain that no provider call started. After a
// provider call starts, use Finish. A job that owns the attempt also owns its
// settlement, so that hold stays unconfirmed. If the release fails for another
// reason, the hold also stays unconfirmed, as Finish does without evidence.
func (t Ticket) Withdraw(ctx context.Context) error {
	if t.owner == nil {
		return nil
	}
	settlement, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.owner.settlementTimeout)
	defer cancel()
	release := t.owner.ledger.ReleaseUndispatched(settlement, t.id)
	if release == nil {
		return nil
	}
	mark := t.owner.ledger.MarkUncertain(settlement, t.id, reservation.UsageUnconfirmed)
	if mark == nil && errors.Is(release, reservation.ErrJobOwned) {
		return nil
	}
	return &Error{AttemptID: t.id, Cause: errors.Join(release, mark)}
}

// Finish durably reconciles authoritative usage before reporting completion.
// Nil evidence preserves the full reservation. Estimates, terminal job states,
// cancellation, and transport failures are not authoritative usage evidence.
// Required settlement uses a bounded context even when the caller disconnects.
// A caller whose provider call did not start uses Withdraw.
func (t Ticket) Finish(ctx context.Context, evidence *reservation.Evidence) error {
	if t.owner == nil {
		return nil
	}
	settlement, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.owner.settlementTimeout)
	defer cancel()
	if evidence == nil {
		if err := t.owner.ledger.MarkUncertain(settlement, t.id, reservation.UsageUnconfirmed); err != nil {
			return &Error{AttemptID: t.id, Cause: err}
		}
		return nil
	}
	owned := *evidence
	if t.tokenOnly {
		owned.Quantities = nil
	}
	if err := t.owner.ledger.Reconcile(settlement, t.id, owned); err != nil {
		mark := t.owner.ledger.RetainEvidence(settlement, t.id, owned)
		return &Error{AttemptID: t.id, Cause: errors.Join(err, mark)}
	}
	return nil
}
