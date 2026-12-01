package ratelimit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/storage"
)

const (
	// StorageSchemaVersion identifies the only rate-limit schema.
	StorageSchemaVersion = 1
	// StoragePrefix is the rate-limit v1 namespace.
	StoragePrefix = "ratelimit:v1:subject:"

	maxCASAttempts = 64
	// maxRecordBytes bounds one fenced record read. A valid record is about 100 bytes.
	maxRecordBytes = 4096
)

var (
	// ErrRepositoryRequired reports an absent rate-limit storage adapter.
	ErrRepositoryRequired = errors.New("rate-limit storage is required")
	// ErrInvalidSubject reports an empty rate-limit identity.
	ErrInvalidSubject = errors.New("rate-limit subject is required")
	// ErrInvalidLimit reports a non-positive request limit.
	ErrInvalidLimit = errors.New("rate-limit limit must be positive")
	// ErrInvalidWindow reports a non-positive limit window.
	ErrInvalidWindow = errors.New("rate-limit window must be positive")
	// ErrConflict reports exhausted compare-and-swap attempts.
	ErrConflict = errors.New("rate-limit update conflict")
	// ErrCorruptRecord reports invalid durable rate-limit data.
	ErrCorruptRecord = errors.New("rate-limit record is invalid")
)

// Clock supplies deterministic repository time.
type Clock interface {
	Now() time.Time
}

// Repository is the atomic rate-limit contract.
type Repository interface {
	Consume(context.Context, string, int64, time.Duration) (Decision, error)
}

type repository struct {
	records records
	clock   Clock
}

// records is the storage seam of one repository. Each implementation keeps
// the same key and the same encoded value, so the storage layout does not change.
type records interface {
	read(context.Context, string) ([]byte, error)
	swap(context.Context, storage.CompareAndSwapMutation) error
}

// kvRecords reads and writes the store with no recovery fence.
type kvRecords struct{ store storage.KVStore }

func (k kvRecords) read(ctx context.Context, key string) ([]byte, error) {
	return k.store.Get(ctx, key)
}

func (k kvRecords) swap(ctx context.Context, mutation storage.CompareAndSwapMutation) error {
	return k.store.CompareAndSwapBatch(ctx, []storage.CompareAndSwapMutation{mutation})
}

// CounterAuthority is the recovery fence of one counter store. Each write runs
// the approved backend incarnation check in the same server script as the write.
type CounterAuthority interface {
	ReadWithLifetime(context.Context, string, int) ([]byte, time.Duration, error)
	CompareAndSwapCounter(context.Context, storage.CompareAndSwapMutation) error
}

// fencedRecords sends each read and write through a recovery authority.
type fencedRecords struct{ authority CounterAuthority }

func (f fencedRecords) read(ctx context.Context, key string) ([]byte, error) {
	data, _, err := f.authority.ReadWithLifetime(ctx, key, maxRecordBytes)
	if errors.Is(err, storage.ErrValueTooLarge) {
		return nil, fmt.Errorf("%w: %w", ErrCorruptRecord, err)
	}
	return data, err
}

func (f fencedRecords) swap(ctx context.Context, mutation storage.CompareAndSwapMutation) error {
	return f.authority.CompareAndSwapCounter(ctx, mutation)
}

type windowRecord struct {
	SchemaVersion int       `json:"schema_version"`
	Revision      uint64    `json:"revision"`
	Count         int64     `json:"count"`
	ResetAt       time.Time `json:"reset_at"`
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Open returns a storage-backed fixed-window repository.
func Open(store storage.KVStore, clock Clock) (Repository, error) {
	if store == nil {
		return nil, ErrRepositoryRequired
	}
	if clock == nil {
		clock = systemClock{}
	}
	return &repository{records: kvRecords{store: store}, clock: clock}, nil
}

// OpenFenced returns a fixed-window repository that reads and writes through
// authority. A shared deployment passes the budget recovery authority, so each
// counter write checks the approved backend incarnation and recovery epoch in
// the same server script as the write. After a primary promotion, the
// promoted node refuses the write, and the gateway refuses the request. The
// promoted node therefore cannot admit again the requests that only the old
// primary counted.
func OpenFenced(authority CounterAuthority, clock Clock) (Repository, error) {
	if authority == nil {
		return nil, ErrRepositoryRequired
	}
	if clock == nil {
		clock = systemClock{}
	}
	return &repository{records: fencedRecords{authority: authority}, clock: clock}, nil
}

func (r *repository) Consume(ctx context.Context, subject string, limit int64, window time.Duration) (Decision, error) {
	if strings.TrimSpace(subject) == "" {
		return Decision{}, ErrInvalidSubject
	}
	if limit <= 0 {
		return Decision{}, ErrInvalidLimit
	}
	if window <= 0 {
		return Decision{}, ErrInvalidWindow
	}
	key := storageKey(subject)
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return Decision{}, err
		}
		now := r.clock.Now()
		currentData, err := r.records.read(ctx, key)
		var current windowRecord
		switch {
		case errors.Is(err, storage.ErrNotFound):
			current = windowRecord{SchemaVersion: StorageSchemaVersion, ResetAt: now.Add(window)}
			currentData = nil
		case err != nil:
			return Decision{}, fmt.Errorf("get rate-limit record: %w", err)
		default:
			current, err = decodeWindow(currentData)
			if err != nil {
				return Decision{}, err
			}
			if !now.Before(current.ResetAt) {
				current = windowRecord{SchemaVersion: StorageSchemaVersion, ResetAt: now.Add(window)}
			}
		}

		updated := current
		updated.Revision++
		updated.Count++
		updatedData, err := json.Marshal(updated)
		if err != nil {
			return Decision{}, fmt.Errorf("encode rate-limit record: %w", err)
		}
		if err := r.records.swap(ctx, storage.CompareAndSwapMutation{
			Key: key, ExpectedValue: currentData, NewValue: updatedData, TTL: updated.ResetAt.Sub(now),
		}); err != nil {
			if errors.Is(err, storage.ErrConflict) {
				continue
			}
			return Decision{}, fmt.Errorf("update rate-limit record: %w", err)
		}
		remaining := limit - updated.Count
		if remaining < 0 {
			remaining = 0
		}
		return Decision{
			Allowed:   updated.Count <= limit,
			Limit:     limit,
			Count:     updated.Count,
			Remaining: remaining,
			ResetAt:   updated.ResetAt,
		}, nil
	}
	return Decision{}, ErrConflict
}

func decodeWindow(data []byte) (windowRecord, error) {
	var stored windowRecord
	if err := json.Unmarshal(data, &stored); err != nil {
		return windowRecord{}, fmt.Errorf("%w: decode: %v", ErrCorruptRecord, err)
	}
	if stored.SchemaVersion != StorageSchemaVersion || stored.Revision == 0 || stored.Count < 1 || stored.ResetAt.IsZero() {
		return windowRecord{}, ErrCorruptRecord
	}
	return stored, nil
}

func storageKey(subject string) string {
	return StoragePrefix + base64.RawURLEncoding.EncodeToString([]byte(subject))
}
