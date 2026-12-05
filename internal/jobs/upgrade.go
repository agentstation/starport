package jobs

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/routing"
	"github.com/agentstation/starport/internal/storage"
)

// ErrUpgradeRefused reports a v1.2.1 job or batch record that cannot convert.
// The error text names the logical key of the record.
var ErrUpgradeRefused = errors.New("jobs: upgrade refused")

// upgradeSourceSchema is the job and batch schema that v1.2.1 writes.
const upgradeSourceSchema = 1

// UpgradeSlot is one outstanding-work claim that a converted job holds.
// The jobslots owner writes the claim record. Kind is "video".
type UpgradeSlot struct {
	Account   string
	ClaimID   string
	JobID     string
	Kind      string
	CreatedAt time.Time
}

// upgradeJobV1 is the job record that v1.2.1 writes at schema 1.
type upgradeJobV1 struct {
	SchemaVersion    int               `json:"schema_version"`
	ID               string            `json:"id"`
	Account          string            `json:"account"`
	KeyID            string            `json:"key_id,omitempty"`
	Model            string            `json:"model"`
	Operation        routing.Operation `json:"operation"`
	Provider         string            `json:"provider"`
	State            JobState          `json:"state"`
	Reason           string            `json:"reason,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	TerminalAt       time.Time         `json:"terminal_at"`
	ProviderJobID    string            `json:"provider_job_id,omitempty"`
	AssetKey         string            `json:"asset_key,omitempty"`
	AssetBytes       int64             `json:"asset_bytes,omitempty"`
	AssetContentType string            `json:"asset_content_type,omitempty"`
	AssetExpiresAt   time.Time         `json:"asset_expires_at"`
	AssetExpiredAt   time.Time         `json:"asset_expired_at"`
	AccountedAt      time.Time         `json:"accounted_at"`
}

// upgradeBatchV1 is the batch record that v1.2.1 writes at schema 1.
type upgradeBatchV1 struct {
	SchemaVersion  int       `json:"schema_version"`
	ID             string    `json:"id"`
	Account        string    `json:"account"`
	KeyID          string    `json:"key_id,omitempty"`
	Endpoint       string    `json:"endpoint"`
	InputFileID    string    `json:"input_file_id"`
	OutputFileID   string    `json:"output_file_id,omitempty"`
	ErrorFileID    string    `json:"error_file_id,omitempty"`
	State          JobState  `json:"state"`
	Reason         string    `json:"reason,omitempty"`
	TotalLines     int       `json:"total_lines,omitempty"`
	CompletedLines int       `json:"completed_lines,omitempty"`
	FailedLines    int       `json:"failed_lines,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	TerminalAt     time.Time `json:"terminal_at"`
}

// UpgradeJobs converts v1.2.1 video job records to the current job schema.
//
// Input prefix: StoragePrefix ("jobs:v1:account:"), at schema 1. Output prefix:
// StoragePrefix, at StorageSchemaVersion, sorted by logical key. The function
// is pure. The operation argument identifies the upgrade run and makes each
// claim ID deterministic.
//
// Schema 1 to 6 adds fields only. Each added field gets the value that current
// code writes for the same state, or its zero value:
//   - A job that v1.2.1 accounted keeps no claim. v1.2.1 released its slot in
//     the same settlement, so SlotID stays empty. NotificationAttemptedAt
//     becomes AccountedAt, because v1.2.1 sent the notification in that call.
//   - A job that v1.2.1 did not account still holds its v1.2.1 slot. It gets a
//     deterministic SlotID, and the function returns one UpgradeSlot for it.
//   - Valuation, CatalogGeneration, ReservationID, the asset digest, and the
//     native, correction, and administrator fields stay zero. v1.2.1 recorded
//     none of them, and their zero values mean that no budget reservation or
//     required settlement applies.
//
// The function drops nothing. It refuses a record with an unknown field, a
// schema other than 1, a key that does not match its account and ID, an
// expiry, or a non-terminal state without a provider job reference.
func UpgradeJobs(source []storage.TransferRecord, operation string) ([]storage.TransferRecord, []UpgradeSlot, error) {
	if strings.TrimSpace(operation) == "" {
		return nil, nil, fmt.Errorf("%w: the upgrade names no operation", ErrUpgradeRefused)
	}
	records, err := sortedUpgradeSource(source, StoragePrefix)
	if err != nil {
		return nil, nil, err
	}
	output := make([]storage.TransferRecord, 0, len(records))
	var slots []UpgradeSlot
	for _, record := range records {
		job, slot, err := upgradeJob(record, operation)
		if err != nil {
			return nil, nil, err
		}
		data, err := encodeJob(job)
		if err != nil {
			return nil, nil, upgradeRefusal(record.Key, err)
		}
		output = append(output, storage.TransferRecord{Key: record.Key, Value: data})
		if slot != nil {
			slots = append(slots, *slot)
		}
	}
	return output, slots, nil
}

func upgradeJob(record storage.TransferRecord, operation string) (Job, *UpgradeSlot, error) {
	var stored upgradeJobV1
	if err := decodeUpgradeRecord(record, &stored, &stored.SchemaVersion); err != nil {
		return Job{}, nil, err
	}
	if record.Key != storageKey(stored.Account, stored.ID) {
		return Job{}, nil, upgradeRefusal(record.Key, errors.New("the key does not match the account and ID"))
	}
	if !stored.State.Terminal() && stored.ProviderJobID == "" {
		return Job{}, nil, upgradeRefusal(record.Key, errors.New("unfinished work has no provider job reference"))
	}
	job := Job{
		ID: stored.ID, Account: stored.Account, KeyID: stored.KeyID,
		Model: stored.Model, Operation: stored.Operation, Provider: stored.Provider,
		State: stored.State, Reason: stored.Reason,
		CreatedAt: stored.CreatedAt, TerminalAt: stored.TerminalAt,
		providerJobID: stored.ProviderJobID,
		AssetKey:      stored.AssetKey, AssetBytes: stored.AssetBytes, AssetContentType: stored.AssetContentType,
		AssetExpiresAt: stored.AssetExpiresAt, AssetExpiredAt: stored.AssetExpiredAt,
		AccountedAt: stored.AccountedAt,
	}
	if job.Accounted() {
		job.NotificationAttemptedAt = job.AccountedAt
		return job, nil, nil
	}
	job.SlotID = upgradeClaimID(operation, job.Account, "video", job.ID)
	return job, &UpgradeSlot{
		Account: job.Account, ClaimID: job.SlotID, JobID: job.ID, Kind: "video",
		CreatedAt: job.CreatedAt.UTC(),
	}, nil
}

// UpgradeBatches converts v1.2.1 batch records to the current batch schema.
//
// Input prefix: BatchStoragePrefix ("batches:v1:account:"), at schema 1.
// Output prefix: BatchStoragePrefix, at BatchStorageSchemaVersion, sorted by
// logical key. The function is pure.
//
// Schema 1 to 5 adds fields only. A terminal v1.2.1 batch has no run left, and
// its result files are final. It therefore gets RunFinished and
// ResultsReleased. It has no line claims (ClaimedLines 0) and no slot claim:
// v1.2.1 released the slot when the run ended. Authorization and
// StoredBytesBound stay zero, because a finished batch does not run again.
//
// The function drops nothing. It refuses a non-terminal batch. v1.2.1 cannot
// resume a batch after a restart, and the current runner needs the caller
// authorization that v1.2.1 did not record. Cancel the batch on v1.2.1
// before the upgrade. It also refuses a record with an unknown field, a schema
// other than 1, a key that does not match its account and ID, or an expiry.
func UpgradeBatches(source []storage.TransferRecord) ([]storage.TransferRecord, error) {
	records, err := sortedUpgradeSource(source, BatchStoragePrefix)
	if err != nil {
		return nil, err
	}
	output := make([]storage.TransferRecord, 0, len(records))
	for _, record := range records {
		var stored upgradeBatchV1
		if err := decodeUpgradeRecord(record, &stored, &stored.SchemaVersion); err != nil {
			return nil, err
		}
		if record.Key != batchStorageKey(stored.Account, stored.ID) {
			return nil, upgradeRefusal(record.Key, errors.New("the key does not match the account and ID"))
		}
		if !stored.State.Terminal() {
			return nil, upgradeRefusal(record.Key, fmt.Errorf("batch is %s; cancel it on v1.2.1 before the upgrade", stored.State))
		}
		data, err := encodeBatch(Batch{
			ResultsReleased: true, RunFinished: true,
			ID: stored.ID, Account: stored.Account, KeyID: stored.KeyID, Endpoint: stored.Endpoint,
			InputFileID: stored.InputFileID, OutputFileID: stored.OutputFileID, ErrorFileID: stored.ErrorFileID,
			State: stored.State, Reason: stored.Reason,
			TotalLines: stored.TotalLines, CompletedLines: stored.CompletedLines, FailedLines: stored.FailedLines,
			CreatedAt: stored.CreatedAt, TerminalAt: stored.TerminalAt,
		})
		if err != nil {
			return nil, upgradeRefusal(record.Key, err)
		}
		output = append(output, storage.TransferRecord{Key: record.Key, Value: data})
	}
	return output, nil
}

// sortedUpgradeSource checks the prefix, expiry, and uniqueness of each key.
func sortedUpgradeSource(source []storage.TransferRecord, prefix string) ([]storage.TransferRecord, error) {
	records := slices.Clone(source)
	slices.SortFunc(records, func(a, b storage.TransferRecord) int { return cmp.Compare(a.Key, b.Key) })
	for index, record := range records {
		switch {
		case !strings.HasPrefix(record.Key, prefix):
			return nil, upgradeRefusal(record.Key, fmt.Errorf("the key is outside %q", prefix))
		case record.ExpiresAtMillis != 0:
			return nil, upgradeRefusal(record.Key, errors.New("the record has an expiry"))
		case index > 0 && records[index-1].Key == record.Key:
			return nil, upgradeRefusal(record.Key, errors.New("the key occurs more than once"))
		}
	}
	return records, nil
}

func decodeUpgradeRecord(record storage.TransferRecord, target any, schema *int) error {
	if err := json.Unmarshal(record.Value, target, json.RejectUnknownMembers(true)); err != nil {
		return upgradeRefusal(record.Key, err)
	}
	if *schema != upgradeSourceSchema {
		return upgradeRefusal(record.Key, fmt.Errorf("schema %d is not the v1.2.1 schema %d", *schema, upgradeSourceSchema))
	}
	return nil
}

func upgradeRefusal(key string, err error) error {
	return fmt.Errorf("%w: record %q: %w", ErrUpgradeRefused, key, err)
}

// upgradeClaimID derives a claim ID that a repeated upgrade run reproduces.
func upgradeClaimID(operation, account, kind, jobID string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{"starport-upgrade-claim", operation, account, kind, jobID}, "\x00")))
	return "slot-" + hex.EncodeToString(sum[:16])
}
