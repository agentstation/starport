package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/agentstation/starmap/pkg/catalogs"
	starmaperrors "github.com/agentstation/starmap/pkg/errors"
	"github.com/agentstation/starmap/runtime"

	"github.com/agentstation/starport/internal/storage"
)

type fleetAcceptance struct {
	Head    runtime.FleetHead      `json:"head"`
	History []GenerationIndexEntry `json:"history"`
}

// AcceptedPublication reads the publication that passed Starport route validation.
func (s *FleetStore) AcceptedPublication(ctx context.Context) (runtime.FleetSnapshot, error) {
	if err := s.checkApproval(ctx); err != nil {
		return runtime.FleetSnapshot{}, err
	}
	for range fleetRetentionAttempts {
		accepted, _, err := s.readAcceptance(ctx)
		if err != nil {
			return runtime.FleetSnapshot{}, fleetReadError(err, "accepted")
		}
		snapshot, err := s.Publication(ctx, accepted.Head)
		if errors.Is(err, starmaperrors.ErrNotFound) {
			current, _, readErr := s.readAcceptance(ctx)
			if readErr != nil {
				return runtime.FleetSnapshot{}, readErr
			}
			if current.Head != accepted.Head {
				continue
			}
			return runtime.FleetSnapshot{}, errors.New("accepted fleet publication is unavailable")
		}
		return snapshot, err
	}
	return runtime.FleetSnapshot{}, fleetStoreConflict("accepted selection changed during the read")
}

// AcceptPublication selects a validated candidate under its original live acquisition grant.
// It compares the complete candidate and accepted predecessors in the same native transaction.
//
// A full publication read can take longer than the maintenance lock lifetime
// under load, and an expired lock refuses the write. Thus the read and the
// decode occur before the lock. Under the lock, the acceptance confirms the
// same retained publication and each precondition again before it writes.
func (s *FleetStore) AcceptPublication(ctx context.Context, selected, expected runtime.FleetHead) error {
	if err := s.checkApproval(ctx); err != nil {
		return err
	}
	if err := selected.Validate(); err != nil {
		return err
	}
	if err := expected.Validate(); err != nil {
		return err
	}
	if selected.Identity != s.identity || (expected != (runtime.FleetHead{}) && expected.Identity != s.identity) {
		return fleetStoreConflict("catalog acceptance belongs to another recovery identity")
	}
	current, _, err := s.readAcceptance(ctx)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if settled, err := acceptanceSettled(current, selected, expected); settled || err != nil {
		return err
	}
	blob, snapshot, err := s.readCandidate(ctx, selected)
	if err != nil {
		return err
	}
	entry, err := fleetIndexEntry(snapshot.Publication.Generation)
	if err != nil {
		return err
	}
	m, err := s.maintain(ctx)
	if err != nil {
		return err
	}
	defer m.finish()
	if err := s.checkApproval(ctx); err != nil {
		return err
	}
	current, encoded, err := s.readAcceptance(ctx)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if settled, err := acceptanceSettled(current, selected, expected); settled || err != nil {
		return err
	}
	if err := m.confirmRetained(ctx, blob); err != nil {
		return err
	}
	history := slices.DeleteFunc(slices.Clone(current.History), func(prior GenerationIndexEntry) bool {
		return prior.GenerationID == entry.GenerationID
	})
	history = append(history, entry)
	if len(history) > catalogGenerationIndexCap {
		history = history[len(history)-catalogGenerationIndexCap:]
	}
	next, err := json.Marshal(fleetAcceptance{Head: selected, History: history})
	if err != nil {
		return err
	}
	grant, err := encodeFleetGrant(snapshot.Publication.Grant)
	if err != nil {
		return err
	}
	head, _ := json.Marshal(selected)
	err = m.mutate(ctx, []storage.CompareAndSwapMutation{
		{Key: s.prefix + "lease", ExpectedValue: grant, NewValue: grant},
		{Key: s.prefix + "head", ExpectedValue: head, NewValue: head},
		{Key: s.prefix + "accepted", ExpectedValue: encoded, NewValue: next},
	}, s.prefix+"lease")
	if errors.Is(err, storage.ErrConflict) {
		return fleetStoreConflict("the original grant, candidate head, or accepted head changed during route validation")
	}
	if err != nil {
		return err
	}
	return nil
}

// acceptanceSettled reports an acceptance that already selects the candidate.
// It refuses a changed accepted predecessor or a candidate that regressed.
func acceptanceSettled(current fleetAcceptance, selected, expected runtime.FleetHead) (bool, error) {
	if current.Head == selected {
		return true, nil
	}
	if current.Head != expected || selected.Revision <= expected.Revision {
		return false, fleetStoreConflict("the accepted catalog predecessor changed or the candidate regressed")
	}
	return false, nil
}

// readCandidate reads and decodes a retained candidate publication without the
// maintenance lock. The caller confirms the returned entry under the lock
// before it writes anything that the decoded publication supplies.
func (s *FleetStore) readCandidate(ctx context.Context, selected runtime.FleetHead) (fleetBlob, runtime.FleetSnapshot, error) {
	reader := &fleetMaintenance{owner: s}
	if err := reader.load(ctx); err != nil {
		return fleetBlob{}, runtime.FleetSnapshot{}, err
	}
	blob, ok := reader.publication(selected)
	if !ok {
		return fleetBlob{}, runtime.FleetSnapshot{}, fleetStoreConflict("candidate publication is no longer retained")
	}
	snapshot, err := reader.read(ctx, blob)
	if errors.Is(err, storage.ErrNotFound) {
		// A collection that started after the inventory read removed the candidate.
		return fleetBlob{}, runtime.FleetSnapshot{}, fleetStoreConflict("candidate publication is no longer retained")
	}
	if err != nil {
		return fleetBlob{}, runtime.FleetSnapshot{}, err
	}
	return blob, snapshot, nil
}

// AcceptedHistory returns a bounded index from the same record as the accepted head.
func (s *FleetStore) AcceptedHistory(ctx context.Context) ([]GenerationIndexEntry, error) {
	if err := s.checkApproval(ctx); err != nil {
		return nil, err
	}
	accepted, _, err := s.readAcceptance(ctx)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	return accepted.History, err
}

func (s *FleetStore) readAcceptance(ctx context.Context) (fleetAcceptance, []byte, error) {
	data, _, err := s.store.ReadWithLifetime(ctx, s.prefix+"accepted", fleetDescriptorMaxBytes)
	if err != nil {
		return fleetAcceptance{}, nil, err
	}
	var accepted fleetAcceptance
	if err := json.Unmarshal(data, &accepted); err != nil {
		return accepted, nil, err
	}
	if err := accepted.Head.Validate(); err != nil {
		return accepted, nil, err
	}
	if accepted.Head.Identity != s.identity || len(accepted.History) == 0 || len(accepted.History) > catalogGenerationIndexCap ||
		accepted.History[len(accepted.History)-1].GenerationID != accepted.Head.GenerationID {
		return accepted, nil, errors.New("invalid fleet acceptance record")
	}
	return accepted, data, nil
}

func fleetIndexEntry(generation catalogs.Generation) (GenerationIndexEntry, error) {
	decoded, err := catalogs.DecodeCatalogPayload(generation.Payload)
	if err != nil {
		return GenerationIndexEntry{}, err
	}
	semantic, err := catalogs.CatalogSemanticChecksum(decoded)
	if err != nil {
		return GenerationIndexEntry{}, err
	}
	return GenerationIndexEntry{GenerationID: generation.Manifest.GenerationID, GeneratedAt: generation.Manifest.GeneratedAt,
		PayloadChecksum: generation.Manifest.Payload.Checksum, SemanticChecksum: semantic}, nil
}
