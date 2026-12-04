package jobslots

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/storage"
)

// ErrUpgradeRefused reports a v1.2.1 outstanding-jobs record or claim input
// that cannot convert. The error text names the key or the claim.
var ErrUpgradeRefused = errors.New("job slots: upgrade refused")

// UpgradeClaim is one outstanding-work claim that converted work holds.
// The work owner produces it. Kind is "video" or "batch".
type UpgradeClaim struct {
	Account   string
	ID        string
	JobID     string
	Kind      string
	CreatedAt time.Time
}

// UpgradeOutstandingJobs converts v1.2.1 outstanding-job counters to claims.
//
// Input prefix: limits.OutstandingJobsPrefix ("limits:v1:outstanding_jobs:"),
// where v1.2.1 writes one plain decimal integer for each account. The claims
// argument lists the work that still holds a slot after its own conversion.
// Output prefixes: limits.OutstandingJobsPrefix, with the current counter
// record, and ClaimStoragePrefix ("limits:v2:job_claims:"), with one attached
// claim for each input claim and one history marker for each account. The
// output is sorted by logical key. The function is pure.
//
// The counter total is the number of claims for the account. The v1.2.1 value
// is read and checked, but it does not set the total: v1.2.1 did not reserve a
// slot for a batch without a bound but released one when the run ended, so the
// value can be below the work or negative, and a batch run that a restart ended
// never released its count, so the value can be above the work. The current
// owner requires each total to equal the claims it holds.
// The function drops the v1.2.1 value. An account with a v1.2.1 counter and
// no claims gets a zero total and its history marker.
func UpgradeOutstandingJobs(source []storage.TransferRecord, claims []UpgradeClaim) ([]storage.TransferRecord, error) {
	accounts := map[string][]Claim{}
	records := slices.Clone(source)
	slices.SortFunc(records, func(a, b storage.TransferRecord) int { return cmp.Compare(a.Key, b.Key) })
	for index, record := range records {
		account, ok := strings.CutPrefix(record.Key, limits.OutstandingJobsPrefix)
		switch {
		case !ok:
			return nil, upgradeRefusal(record.Key, fmt.Errorf("the key is outside %q", limits.OutstandingJobsPrefix))
		case !validID(account):
			return nil, upgradeRefusal(record.Key, errors.New("the key names no valid account"))
		case record.ExpiresAtMillis != 0:
			return nil, upgradeRefusal(record.Key, errors.New("the record has an expiry"))
		case index > 0 && records[index-1].Key == record.Key:
			return nil, upgradeRefusal(record.Key, errors.New("the key occurs more than once"))
		}
		if _, err := decodeUpgradeCount(record.Value); err != nil {
			return nil, upgradeRefusal(record.Key, err)
		}
		accounts[account] = nil
	}
	ids := map[[2]string]bool{}
	work := map[[3]string]bool{}
	for _, input := range claims {
		claim := Claim{
			Version: recordVersion, CreatedAt: input.CreatedAt.UTC(), Attached: true,
			Account: input.Account, ID: input.ID, JobID: input.JobID, Kind: input.Kind,
		}
		name := fmt.Sprintf("claim %q for %s %q", input.ID, input.Kind, input.JobID)
		switch {
		case !claim.valid():
			return nil, fmt.Errorf("%w: %s: the claim is incomplete", ErrUpgradeRefused, name)
		case ids[[2]string{claim.Account, claim.ID}]:
			return nil, fmt.Errorf("%w: %s: the claim ID occurs more than once", ErrUpgradeRefused, name)
		case work[[3]string{claim.Account, claim.Kind, claim.JobID}]:
			return nil, fmt.Errorf("%w: %s: the work holds more than one claim", ErrUpgradeRefused, name)
		}
		ids[[2]string{claim.Account, claim.ID}] = true
		work[[3]string{claim.Account, claim.Kind, claim.JobID}] = true
		accounts[claim.Account] = append(accounts[claim.Account], claim)
	}
	var output []storage.TransferRecord
	for account, held := range accounts {
		total, err := json.Marshal(counter{Version: recordVersion, Total: int64(len(held))})
		if err != nil {
			return nil, err
		}
		output = append(output,
			storage.TransferRecord{Key: countKey(account), Value: total},
			storage.TransferRecord{Key: historyKey(account), Value: []byte("3")},
		)
		for _, claim := range held {
			data, err := json.Marshal(claim)
			if err != nil {
				return nil, err
			}
			output = append(output, storage.TransferRecord{Key: claimKey(account, claim.ID), Value: data})
		}
	}
	slices.SortFunc(output, func(a, b storage.TransferRecord) int { return cmp.Compare(a.Key, b.Key) })
	return output, nil
}

// decodeUpgradeCount reads the plain decimal integer of v1.2.1. Each v1.2.1
// backend writes this form. The value can be negative: v1.2.1 released a batch
// slot in the run defer also when the batch reserved none, because its account
// had no bound.
func decodeUpgradeCount(value []byte) (int64, error) {
	text := string(value)
	count, err := strconv.ParseInt(text, 10, 64)
	if err != nil || strconv.FormatInt(count, 10) != text {
		return 0, fmt.Errorf("the value %q is not a v1.2.1 count", value)
	}
	return count, nil
}

func upgradeRefusal(key string, err error) error {
	return fmt.Errorf("%w: record %q: %w", ErrUpgradeRefused, key, err)
}
