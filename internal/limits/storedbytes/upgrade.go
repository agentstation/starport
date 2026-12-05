package storedbytes

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/storage"
)

// upgradeV1Prefix is the v1.2.1 stored-byte counter namespace. Only
// UpgradeStoredBytes reads it.
const upgradeV1Prefix = "limits:v1:stored_bytes:"

// ErrUpgradeRecordInvalid refuses a stored-byte upgrade input that the
// converter cannot read.
var ErrUpgradeRecordInvalid = errors.New("stored byte upgrade input is invalid")

// UpgradeFile is one file that the file converter installs as a metered
// file record. The upgrade composition maps each converted file record to
// one UpgradeFile.
//
// Measured is true when the file bytes landed (a ready or a deleting file).
// It is false for a pending file, which a later Resize measures. Bound is the
// stored-byte bound that a later Resize of an unmeasured claim applies. Zero
// means no bound.
type UpgradeFile struct {
	AccountID string
	FileID    string
	Size      int64
	Measured  bool
	Bound     int64
}

// UpgradeStoredBytes converts the v1.2.1 stored-byte counters into the
// current byte history.
//
// Input prefixes: source holds only "limits:v1:stored_bytes:" records with
// logical keys. Each value is the v1.2.1 plain decimal counter, with no
// expiry. files holds every metered file that the file converter installs.
//
// Output prefixes: "limits:v2:stored_bytes:", sorted by key. For each
// account that has a file or a v1 counter, the output holds one total. For
// each file, it holds one attached, unreleased claim with the file size. The
// claim records at as its creation time.
//
// Rule: the total is the sum of the file sizes. The v1 counter is not
// evidence of the total. The current invariants require the total to equal
// the sum of the held claims, and a ready file's claim to equal the file
// size. The v1.2.1 meter left its counter too high when a release failed,
// and it did not count a zero-byte file. Its DECRBY has no floor, so the
// counter can also be negative. A counter that differs from the file sum is
// thus dropped, not refused. An account with a counter and no file gets a
// zero total.
//
// Drops: every v1 counter record.
//
// Refusals name the record or the file: a key outside the input prefix, an
// empty or oversized holder, a counter that is not a decimal int64 (the only
// form INCRBY and DECRBY write), a counter with an expiry (v1.2.1 sets none),
// a duplicate counter or file, an empty or oversized file identity, a
// negative size or bound, a zero at, or a total that overflows.
func UpgradeStoredBytes(source []storage.TransferRecord, files []UpgradeFile, at time.Time) ([]storage.TransferRecord, error) {
	if at.IsZero() {
		return nil, fmt.Errorf("upgrade stored bytes: %w: conversion time is zero", ErrUpgradeRecordInvalid)
	}
	at = at.UTC()
	totals := make(map[string]int64)
	counters := make(map[string]bool, len(source))
	for _, record := range source {
		holder, ok := strings.CutPrefix(record.Key, upgradeV1Prefix)
		if !ok || !validUpgradeIdentity(holder) {
			return nil, fmt.Errorf("upgrade record %q: %w: key is not a stored-byte counter", record.Key, ErrUpgradeRecordInvalid)
		}
		if record.ExpiresAtMillis != 0 {
			return nil, fmt.Errorf("upgrade record %q: %w: counter has an expiry", record.Key, ErrUpgradeRecordInvalid)
		}
		if counters[holder] {
			return nil, fmt.Errorf("upgrade record %q: %w: duplicate counter", record.Key, ErrUpgradeRecordInvalid)
		}
		if _, err := strconv.ParseInt(string(record.Value), 10, 64); err != nil {
			return nil, fmt.Errorf("upgrade record %q: %w: counter is not an integer", record.Key, ErrUpgradeRecordInvalid)
		}
		counters[holder] = true
		totals[holder] = 0
	}
	type fileKey struct{ account, id string }
	seen := make(map[fileKey]bool, len(files))
	result := make([]storage.TransferRecord, 0, len(files)+len(totals))
	for _, file := range files {
		if !validUpgradeIdentity(file.AccountID) || file.FileID == "" || len(file.FileID) > 512 {
			return nil, fmt.Errorf("upgrade file %q in account %q: %w: invalid identity", file.FileID, file.AccountID, ErrUpgradeRecordInvalid)
		}
		key := fileKey{file.AccountID, file.FileID}
		if seen[key] {
			return nil, fmt.Errorf("upgrade file %q in account %q: %w: duplicate file", file.FileID, file.AccountID, ErrUpgradeRecordInvalid)
		}
		seen[key] = true
		if file.Size < 0 || file.Bound < 0 {
			return nil, fmt.Errorf("upgrade file %q in account %q: %w: negative size or bound", file.FileID, file.AccountID, ErrUpgradeRecordInvalid)
		}
		held := totals[file.AccountID]
		if file.Size > math.MaxInt64-held {
			return nil, fmt.Errorf("upgrade file %q in account %q: %w: account total overflows", file.FileID, file.AccountID, ErrUpgradeRecordInvalid)
		}
		totals[file.AccountID] = held + file.Size
		claim := byteClaim{
			Version:   StoredBytesSchemaVersion,
			Holder:    file.AccountID,
			ID:        file.FileID,
			Initial:   file.Size,
			Bytes:     file.Size,
			Bound:     file.Bound,
			Measured:  file.Measured,
			Attached:  true,
			CreatedAt: at,
		}
		data, err := json.Marshal(claim)
		if err != nil {
			return nil, err
		}
		result = append(result, storage.TransferRecord{Key: byteClaimKey(file.AccountID, file.FileID), Value: data})
	}
	for holder, bytes := range totals {
		data, err := json.Marshal(byteTotal{Version: StoredBytesSchemaVersion, Bytes: bytes})
		if err != nil {
			return nil, err
		}
		result = append(result, storage.TransferRecord{Key: byteTotalKey(holder), Value: data})
	}
	slices.SortFunc(result, func(a, b storage.TransferRecord) int { return cmp.Compare(a.Key, b.Key) })
	return result, nil
}

// validUpgradeIdentity applies the holder rule that recovery verification
// applies to a converted record.
func validUpgradeIdentity(holder string) bool {
	return strings.TrimSpace(holder) != "" && len(holder) <= 512
}
