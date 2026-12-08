package reservation

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/storage"
)

const attemptPrefix = "budget:v1:attempt:"

// Scanner enumerates identifiers. It grants no authority to read or change balances.
type Scanner interface {
	ScanPage(context.Context, string, string, int) (storage.KeyPage, error)
}

// Recovery retries durable measured usage through the repository's original
// storage authority. It also settles each unconfirmed hold at its full bound
// after the last window of the hold ends. It settles a hold that a gateway
// crash left in the Dispatched state the same way, 24 hours after the last
// window of the hold ends. One background worker owns its
// cursor and calls Pass in sequence. Separate replicas can recover the same
// evidence safely.
type Recovery struct {
	repository *Repository
	scanner    Scanner
	cursor     string
	keys       []string
	end        bool
}

// RecoveryResult counts observations in one bounded pass, not fleet totals.
// Recovered includes exact settlements another worker completed concurrently
// and unconfirmed or crashed holds settled at their bound.
type RecoveryResult struct {
	Scanned   int
	Recovered int
	Held      int
	Failed    int
	Complete  bool
}

// NewRecovery constructs a worker without scanning or starting background work.
// The scanner must enumerate the same logical store as the repository authority.
func NewRecovery(repository *Repository, scanner Scanner) (*Recovery, error) {
	if repository == nil || scanner == nil {
		return nil, ErrInvalid
	}
	return &Recovery{repository: repository, scanner: scanner}, nil
}

// Pass spends at most maxWork scan or record operations. The caller supplies a
// deadline for storage work. Unread keys and the native cursor survive between
// passes, including an oversized native page. Restart safely replays the scan.
// No usage evidence means no refund, even after a deadline, a process restart,
// or the end of a budget window.
func (r *Recovery) Pass(ctx context.Context, maxWork int) (RecoveryResult, error) {
	var result RecoveryResult
	if maxWork < 1 || maxWork > 1000 {
		return result, ErrInvalid
	}
	var firstError error
	for range maxWork {
		if err := ctx.Err(); err != nil {
			return result, errors.Join(firstError, err)
		}
		if len(r.keys) == 0 {
			page, err := r.scanner.ScanPage(ctx, attemptPrefix, r.cursor, min(maxWork, 128))
			if err != nil {
				// Native cursors cannot survive backend replacement. Replaying
				// keys cannot settle twice or change the repository authority.
				r.cursor = ""
				return result, errors.Join(firstError, err)
			}
			r.keys, r.cursor, r.end = page.Keys, page.Next, page.Next == ""
		} else {
			key := r.keys[0]
			recovered, held, err := r.recover(ctx, key)
			if ctx.Err() != nil {
				// Retry this key, including a write with a lost acknowledgement.
				return result, errors.Join(firstError, err, ctx.Err())
			}
			r.keys[0], r.keys = "", r.keys[1:]
			result.Scanned++
			switch {
			case err != nil:
				result.Failed++
				if firstError == nil {
					firstError = err
				}
			case recovered:
				result.Recovered++
			case held:
				result.Held++
			}
		}
		if len(r.keys) == 0 && r.end {
			r.keys, r.cursor, r.end = nil, "", false
			result.Complete = true
			return result, firstError
		}
	}
	return result, firstError
}

func (r *Recovery) recover(ctx context.Context, key string) (recovered, held bool, err error) {
	if !strings.HasPrefix(key, attemptPrefix) {
		return false, false, ErrUnavailable
	}
	record, _, err := r.repository.readRecordKey(ctx, key)
	if err != nil {
		return false, false, err
	}
	if record.Pending != nil {
		err = r.repository.ReconcileRetained(ctx, record.Attempt.ID)
		return err == nil, false, err
	}
	if grace, evidenceID, ok := expiry(record); ok {
		now, err := r.repository.store.AuthorityTime(ctx)
		if err != nil {
			return false, false, err
		}
		if !now.Before(latestWindowEnd(record.Bindings).Add(grace)) {
			err = r.repository.Reconcile(ctx, record.Attempt.ID, heldEvidence(record.Attempt, evidenceID))
			return err == nil, false, err
		}
	}
	return false, record.State != Settled && record.State != Canceled, nil
}

// UsageUnconfirmed is the uncertainty reason for an attempt that ended before
// the provider reported its usage.
const UsageUnconfirmed = "provider_usage_unconfirmed"

const (
	// uncertainHoldEvidenceID identifies the settlement of an unconfirmed hold at its bound.
	uncertainHoldEvidenceID = "uncertain-hold-window-ended"
	// dispatchedHoldEvidenceID identifies the settlement at its bound of a
	// hold that a gateway crash left in the Dispatched state.
	dispatchedHoldEvidenceID = "dispatched-hold-grace-ended"
)

// dispatchedHoldGrace is the time after the last window end before recovery
// settles a Dispatched hold. A Dispatched hold can belong to a request that
// still runs on another replica, for example a long stream that crosses the
// window end. The grace lets that request settle with its measured usage
// first. Only a hold that a gateway crash left after Begin stays Dispatched
// for this long.
const dispatchedHoldGrace = 24 * time.Hour

// expiry reports a hold that no job, retained evidence, valuation overflow, or
// dispute owns. Only these holds settle at their bound. It also gives the time
// after the last window end and the evidence ID of the settlement. An
// unconfirmed hold has no grace, because its request has ended.
func expiry(record *Record) (grace time.Duration, evidenceID string, ok bool) {
	if record.JobID != "" || record.Pending != nil || record.Unresolved != nil || record.DisputeID != "" {
		return 0, "", false
	}
	switch {
	case record.State == Uncertain && record.Reason == UsageUnconfirmed:
		return 0, uncertainHoldEvidenceID, true
	case record.State == Dispatched:
		return dispatchedHoldGrace, dispatchedHoldEvidenceID, true
	}
	return 0, "", false
}

// latestWindowEnd is the time after which the hold blocks no admission window.
func latestWindowEnd(bindings []Binding) time.Time {
	var end time.Time
	for _, binding := range bindings {
		if binding.Window.End.After(end) {
			end = binding.Window.End
		}
	}
	return end
}

// heldEvidence charges exactly the deducted capacity of every binding, so
// settlement moves reserved capacity to consumed without a refund.
func heldEvidence(attempt Attempt, id string) Evidence {
	return Evidence{ID: id, Quantities: maps.Clone(attempt.Bound), Tokens: attempt.TokenBound}
}
