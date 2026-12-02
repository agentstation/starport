package jobs

import (
	"fmt"
	"time"
)

// DefaultLifetime bounds automatic polling. Explicit reconciliation can check
// an unresolved provider outcome after this interval.
const DefaultLifetime = time.Hour

// PollPolicy bounds what one job costs in provider requests.
//
// Polling spends the account's own credential on asking rather than on work.
// Starport runs no polling scheduler: it asks the provider once for each read,
// cancellation, or reconciliation, so the caller sets the cadence. Lifetime
// stops automatic polling: without it a provider that never reaches a terminal
// state would let each read spend a provider request for as long as the record
// exists.
type PollPolicy struct {
	// Lifetime is measured from the job's creation, not from the last poll, so
	// a provider that keeps reporting progress cannot extend it.
	Lifetime time.Duration
}

// DefaultPollPolicy returns the bounds Starport applies when an operator states
// none.
func DefaultPollPolicy() PollPolicy {
	return PollPolicy{Lifetime: DefaultLifetime}
}

// Validate reports whether the bounds describe a policy that terminates.
func (p PollPolicy) Validate() error {
	if p.Lifetime <= 0 {
		return fmt.Errorf("%w: the lifetime is not positive", ErrInvalidJob)
	}
	return nil
}

// Spent reports whether the job has outlived the budget. A terminal job is
// never spent: it already reached its answer, and its record stays readable for
// as long as the retention window AMJ6 states.
func (p PollPolicy) Spent(job Job, now time.Time) bool {
	if job.State.Terminal() {
		return false
	}
	return !now.Before(job.CreatedAt.Add(p.Lifetime))
}
