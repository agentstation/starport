package recovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/agentstation/starport/internal/storage"
)

// upgradeEvidencePrefix marks recovery evidence that an upgrade path wrote.
const upgradeEvidencePrefix = "upgrade:"

// UpgradeApproval names the verified result of one upgrade path run.
// PathID is the stable path ID of the upgrade registry. ConvertedDigest and
// ProofDigest are lowercase hexadecimal SHA-256 digests of the converted
// bundle and of the proof capture. The upgrade runner verifies them. This
// type only carries them into the recovery evidence.
type UpgradeApproval struct {
	PathID          string
	ConvertedDigest string
	ProofDigest     string
}

// Evidence returns the recovery evidence
// "upgrade:<path>:<converted digest>:<proof digest>".
func (a UpgradeApproval) Evidence() (string, error) {
	if !validUpgradePathID(a.PathID) {
		return "", errors.New("upgrade approval requires a path ID of 1–64 bytes without a colon, space, or control character")
	}
	if !historyDigest(a.ConvertedDigest) || !historyDigest(a.ProofDigest) {
		return "", errors.New("upgrade approval requires lowercase hexadecimal SHA-256 converted and proof digests")
	}
	return upgradeEvidencePrefix + a.PathID + ":" + a.ConvertedDigest + ":" + a.ProofDigest, nil
}

// validUpgradePathID uses the same rule as the upgrade path registry.
func validUpgradePathID(id string) bool {
	return id != "" && len(id) <= 64 && !strings.ContainsFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == ':'
	})
}

// ApproveUpgrade opens the closed epoch-1 record of an upgraded deployment and
// grants its first catalog publication.
//
// It accepts only the record that the upgrade closed boundary wrote: epoch 1
// and closed. A later epoch or an open record refuses with ErrConflict. It
// uses the same two-store order as ApproveAuthority. First it writes the
// namespaced KV authority record. Then one SQL update opens the record with the
// evidence of approval and sets bootstrap_allowed to 1, because an upgraded
// deployment has no catalog generation yet.
//
// A process exit after the KV write leaves the record closed. An exact retry,
// with the same backend, approval, and operation, finishes the same record.
// A retry with other arguments refuses. A retry after success returns the
// record and grants no second publication.
//
// This method does not verify the conversion, the proof capture, or the
// digests. The upgrade runner must verify them, and fence all writers, first.
func (w *Witness) ApproveUpgrade(ctx context.Context, backend storage.IncarnationProvider, expected Record, identity string, approval UpgradeApproval, operation string) (Record, error) {
	if expected.Epoch != 1 || expected.Open {
		return Record{}, ErrConflict
	}
	evidence, err := approval.Evidence()
	if err != nil {
		return Record{}, err
	}
	next, err := w.prepareAuthority(ctx, backend, expected, identity, evidence, operation)
	if err != nil {
		return Record{}, err
	}
	current, err := w.Current(ctx, expected.DeploymentID)
	if err != nil {
		return Record{}, err
	}
	if current == next {
		return next, nil
	}
	result, err := w.db.ExecContext(ctx, w.db.Bind(`UPDATE catalog_recovery
SET gate_open = 1, backend_id = ?, evidence = ?, bootstrap_allowed = 1
WHERE deployment_id = ? AND epoch = 1 AND gate_open = 0 AND backend_id = ? AND evidence = ?`),
		next.BackendID, next.Evidence, expected.DeploymentID, expected.BackendID, expected.Evidence)
	if err != nil {
		return Record{}, fmt.Errorf("approve catalog recovery upgrade: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Record{}, err
	}
	if count != 1 {
		return Record{}, ErrConflict
	}
	return next, nil
}
