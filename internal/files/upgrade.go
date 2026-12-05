package files

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/storage"
)

// upgradeSourceSchemaVersion is the file record schema that v1.2.0 and v1.2.1
// write.
const upgradeSourceSchemaVersion = 1

// upgradeSourceRecord is the v1.2.1 durable file record. Only UpgradeRecords
// decodes it.
type upgradeSourceRecord struct {
	SchemaVersion int       `json:"schema_version"`
	ID            string    `json:"id"`
	Account       string    `json:"account"`
	Filename      string    `json:"filename"`
	Purpose       Purpose   `json:"purpose"`
	Bytes         int64     `json:"bytes"`
	State         FileState `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	BlobKey       string    `json:"blob_key"`
}

// UpgradeStoredFile is one converted file record that holds bytes in the
// account's stored-byte total.
//
// v1.2.1 releases the bytes of a file only after it deletes the record, so
// each captured record, in each state, is still in the v1.2.1 total. The
// stored-byte converter makes one attached claim for each entry: Account is
// the holder, ID is the claim ID, and Bytes is the claim size. A ready file
// needs a measured claim of exactly Bytes.
type UpgradeStoredFile struct {
	Account string
	ID      string
	Bytes   int64
	State   FileState
}

// UpgradeRecords converts the v1.2.0 and v1.2.1 file records to the current
// schema.
//
// Input prefix: StoragePrefix (files:v1:account:), as v1.2.1 wrote it, with
// logical keys and schema 1 values. Output prefix: the same keys with the
// current schema. The function drops no record. It also returns one
// UpgradeStoredFile for each output record, in key order.
//
// Each converted record keeps its identifier, account, filename, purpose,
// size, state, creation time, expiry, blob key, and captured TTL. The blob
// key stays the same, because internal/blob keeps the logical key of a flat
// v1.2.1 object and changes only its layout. The fields that schemas 2 to 5
// added get these values:
//
//   - metered is true. The gateway always wires a stored-byte meter, and the
//     v1.2.1 total counts each record.
//   - output_identity, output_digest, output_bound, and output_published are
//     empty. v1.2.1 has no output identity, so a v1.2.1 batch output is a
//     plain file that lists and reads as it did in v1.2.1. A completed batch
//     does not prepare its output again.
//
// The function is pure. A record that it cannot read refuses the whole call
// with an error that names the key.
func UpgradeRecords(source []storage.TransferRecord) ([]storage.TransferRecord, []UpgradeStoredFile, error) {
	ordered := slices.Clone(source)
	slices.SortFunc(ordered, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) })
	records := make([]storage.TransferRecord, 0, len(ordered))
	stored := make([]UpgradeStoredFile, 0, len(ordered))
	for index, record := range ordered {
		if index > 0 && ordered[index-1].Key == record.Key {
			return nil, nil, upgradeRefusal(record.Key, "the key occurs more than once")
		}
		file, err := upgradeFile(record)
		if err != nil {
			return nil, nil, err
		}
		value, err := encodeFile(file)
		if err != nil {
			return nil, nil, upgradeRefusal(record.Key, err.Error())
		}
		// The converted value must pass the strict recovery decoder, which also
		// checks the blob key.
		var retained RecoveryFile
		if err := retained.UnmarshalJSON(value); err != nil {
			return nil, nil, upgradeRefusal(record.Key, err.Error())
		}
		records = append(records, storage.TransferRecord{Key: record.Key, Value: value, ExpiresAtMillis: record.ExpiresAtMillis})
		stored = append(stored, UpgradeStoredFile{Account: file.Account, ID: file.ID, Bytes: file.Bytes, State: file.State})
	}
	return records, stored, nil
}

func upgradeFile(record storage.TransferRecord) (File, error) {
	if !strings.HasPrefix(record.Key, StoragePrefix) {
		return File{}, upgradeRefusal(record.Key, "the key is not a file record key")
	}
	if len(record.Value) > 16384 {
		return File{}, upgradeRefusal(record.Key, "the record is larger than 16384 bytes")
	}
	var stored upgradeSourceRecord
	if err := json.Unmarshal(record.Value, &stored, json.RejectUnknownMembers(true)); err != nil {
		return File{}, upgradeRefusal(record.Key, "decode: "+err.Error())
	}
	if stored.SchemaVersion != upgradeSourceSchemaVersion {
		return File{}, upgradeRefusal(record.Key, fmt.Sprintf("unsupported source schema %d", stored.SchemaVersion))
	}
	if record.Key != storageKey(stored.Account, stored.ID) {
		return File{}, upgradeRefusal(record.Key, "the key does not name the record's account and identifier")
	}
	return File{
		ID:        stored.ID,
		Account:   stored.Account,
		Filename:  stored.Filename,
		Purpose:   stored.Purpose,
		Bytes:     stored.Bytes,
		State:     stored.State,
		CreatedAt: stored.CreatedAt,
		ExpiresAt: stored.ExpiresAt,
		blobKey:   stored.BlobKey,
		metered:   true,
	}, nil
}

func upgradeRefusal(key, reason string) error {
	return fmt.Errorf("%w: upgrade %s: %s", ErrCorruptRecord, key, reason)
}
