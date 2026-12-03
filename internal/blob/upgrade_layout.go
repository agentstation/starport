package blob

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ErrUpgradeLayoutConflict refuses an object store that differs from the
// layout upgrade manifest. The error names the object. The upgrade changes no
// object after the refusal.
var ErrUpgradeLayoutConflict = errors.New("blob: object store differs from the layout upgrade manifest")

// UpgradeLayoutObject is one v1.2.1 object and its portable address.
//
// Name is the object name under the configured prefix as v1.2.1 wrote it: a
// flat key, or a key under the retained namespace. Address is the portable
// address of the same logical key. Size and SHA256 describe the bytes that the
// plan read.
type UpgradeLayoutObject struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

// UpgradeLayoutManifest lists every object that a layout upgrade moves.
//
// Objects is sorted by name. SHA256 is the digest of the canonical JSON of
// Objects. The caller persists the manifest before the first call to
// UpgradeLayout, because UpgradeLayout deletes the original objects and only
// the manifest can restore their names.
type UpgradeLayoutManifest struct {
	Objects []UpgradeLayoutObject `json:"objects"`
	SHA256  string                `json:"sha256"`
}

// PlanUpgradeLayout reads a v1.2.1 object store prefix and returns the
// manifest of its layout upgrade. It changes no object.
//
// It maps each object name with the same rule that the legacy snapshot uses.
// It refuses a prefix that already holds the layout receipt, and it refuses an
// object name that is not a v1.2.1 name, with the name in the error. The caller
// must fence every writer of the prefix before the plan.
//
// Plan only once for each operation. After UpgradeLayout starts, original
// objects can be absent, and a new plan cannot describe them. A resume passes
// the persisted manifest to UpgradeLayout or to RollbackUpgradeLayout and does
// not plan again.
func PlanUpgradeLayout(ctx context.Context, store *ObjectStore) (UpgradeLayoutManifest, error) {
	if store == nil {
		return UpgradeLayoutManifest{}, errors.New("blob: layout upgrade requires object storage")
	}
	if err := store.readLayout(ctx); !isAbsent(err) {
		if err != nil {
			return UpgradeLayoutManifest{}, err
		}
		return UpgradeLayoutManifest{}, errors.New("blob: selected storage already uses the portable layout")
	}
	var objects []UpgradeLayoutObject
	err := store.listUpgradeLayout(ctx, func(name string) error {
		address, err := legacyBlobAddress(name)
		if err != nil {
			return fmt.Errorf("blob: layout upgrade refuses the object %q: %w", name, err)
		}
		state, err := store.upgradeLayoutState(ctx, name)
		if err != nil {
			return err
		}
		if !state.present {
			return fmt.Errorf("%w: %s disappeared during the plan", ErrUpgradeLayoutConflict, name)
		}
		objects = append(objects, UpgradeLayoutObject{Name: name, Address: address, Size: state.size, SHA256: state.sha256})
		return nil
	})
	if err != nil {
		return UpgradeLayoutManifest{}, err
	}
	slices.SortFunc(objects, func(a, b UpgradeLayoutObject) int { return cmp.Compare(a.Name, b.Name) })
	digest, err := upgradeLayoutDigest(objects)
	if err != nil {
		return UpgradeLayoutManifest{}, err
	}
	return UpgradeLayoutManifest{Objects: objects, SHA256: digest}, nil
}

// UpgradeLayout moves each manifest object to its portable address.
//
// It copies each original to its address when the copy is absent, and it
// verifies the size and digest of each copy. A copy with other bytes refuses.
// Before the receipt exists, an object name outside the manifest refuses. It
// then writes the layout receipt, which permits the current runtime to open the
// prefix. Last, it deletes each original. It checks every original against the
// manifest before it deletes any.
//
// A rerun after a crash at any step completes the move. A rerun after
// completion changes nothing. The caller fences every writer and persists the
// manifest before the first call.
func UpgradeLayout(ctx context.Context, store *ObjectStore, manifest UpgradeLayoutManifest) error {
	if store == nil {
		return errors.New("blob: layout upgrade requires object storage")
	}
	if err := manifest.check(); err != nil {
		return err
	}
	err := store.readLayout(ctx)
	if err != nil && !isAbsent(err) {
		return err
	}
	if isAbsent(err) {
		if err := store.checkUpgradeLayoutNames(ctx, manifest); err != nil {
			return err
		}
	}
	for _, object := range manifest.Objects {
		state, err := store.upgradeLayoutState(ctx, object.Address)
		if err != nil {
			return err
		}
		if !state.present {
			if err := store.copyUpgradeLayout(ctx, object.Name, object.Address); err != nil {
				return err
			}
			if state, err = store.upgradeLayoutState(ctx, object.Address); err != nil {
				return err
			}
		}
		if !state.equal(object) {
			return fmt.Errorf("%w: the copy of %s at %s", ErrUpgradeLayoutConflict, object.Name, object.Address)
		}
	}
	_, err = store.client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(store.objectKey(blobLayoutKey)), Body: strings.NewReader(blobLayoutVersion), IfNoneMatch: aws.String("*")})
	if err != nil && !isPublicationConflict(err) {
		return err
	}
	if err := store.readLayout(ctx); err != nil {
		return err
	}
	return store.deleteUpgradeLayout(ctx, manifest, func(object UpgradeLayoutObject) string { return object.Name })
}

// RollbackUpgradeLayout gives a v1.2.1 object store prefix back its original
// objects.
//
// It copies each absent original back from its portable address and verifies
// its digest. An original with other bytes refuses. It then deletes the layout
// receipt and each manifest copy, and nothing else. It checks every copy
// against the manifest before it deletes any. A rerun after a crash at any step
// completes the rollback. A rerun after completion changes nothing.
//
// The layout move becomes final when the operator approves the upgrade. After
// that, the current runtime writes portable objects, and a rollback is not
// supported.
func RollbackUpgradeLayout(ctx context.Context, store *ObjectStore, manifest UpgradeLayoutManifest) error {
	if store == nil {
		return errors.New("blob: layout rollback requires object storage")
	}
	if err := manifest.check(); err != nil {
		return err
	}
	for _, object := range manifest.Objects {
		state, err := store.upgradeLayoutState(ctx, object.Name)
		if err != nil {
			return err
		}
		if !state.present {
			if err := store.copyUpgradeLayout(ctx, object.Address, object.Name); err != nil {
				return err
			}
			if state, err = store.upgradeLayoutState(ctx, object.Name); err != nil {
				return err
			}
		}
		if !state.equal(object) {
			return fmt.Errorf("%w: the original %s", ErrUpgradeLayoutConflict, object.Name)
		}
	}
	copies := map[string]upgradeLayoutState{}
	for _, object := range manifest.Objects {
		state, err := store.upgradeLayoutState(ctx, object.Address)
		if err != nil {
			return err
		}
		if state.present && !state.equal(object) {
			return fmt.Errorf("%w: the copy of %s at %s", ErrUpgradeLayoutConflict, object.Name, object.Address)
		}
		copies[object.Address] = state
	}
	// The receipt goes first. A crash before the last copy is gone then leaves a
	// prefix that the current runtime refuses to open.
	result, err := store.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(store.objectKey(blobLayoutKey))})
	switch {
	case isAbsent(err):
	case err != nil:
		return err
	default:
		data, readErr := io.ReadAll(io.LimitReader(result.Body, int64(len(blobLayoutVersion)+1)))
		if err := errors.Join(readErr, result.Body.Close()); err != nil {
			return err
		}
		if string(data) != blobLayoutVersion {
			return fmt.Errorf("%w: the layout receipt", ErrUpgradeLayoutConflict)
		}
		if err := store.deleteUpgradeLayoutObject(ctx, blobLayoutKey, aws.ToString(result.ETag)); err != nil {
			return err
		}
	}
	for _, object := range manifest.Objects {
		if state := copies[object.Address]; state.present {
			if err := store.deleteUpgradeLayoutObject(ctx, object.Address, state.etag); err != nil {
				return err
			}
		}
	}
	return nil
}

// upgradeLayoutDigest is the digest of the canonical JSON of the objects.
func upgradeLayoutDigest(objects []UpgradeLayoutObject) (string, error) {
	if objects == nil {
		objects = []UpgradeLayoutObject{}
	}
	body, err := json.Marshal(objects)
	if err != nil {
		return "", err
	}
	return blobDigest(body), nil
}

// check refuses a manifest that PlanUpgradeLayout cannot have returned.
func (m UpgradeLayoutManifest) check() error {
	digest, err := upgradeLayoutDigest(m.Objects)
	if err != nil {
		return err
	}
	if m.SHA256 != digest {
		return errors.New("blob: layout upgrade manifest digest does not match its objects")
	}
	for i, object := range m.Objects {
		if i > 0 && m.Objects[i-1].Name >= object.Name {
			return errors.New("blob: layout upgrade manifest is not sorted by unique name")
		}
		address, err := legacyBlobAddress(object.Name)
		if err != nil || address != object.Address || object.Size < 0 || !activationDigest(object.SHA256) {
			return fmt.Errorf("blob: layout upgrade manifest holds an invalid object %q", object.Name)
		}
	}
	return nil
}

// listUpgradeLayout visits each object name under the prefix.
func (o *ObjectStore) listUpgradeLayout(ctx context.Context, visit func(string) error) error {
	paginator := s3.NewListObjectsV2Paginator(o.client, &s3.ListObjectsV2Input{Bucket: aws.String(o.bucket), Prefix: aws.String(o.listPrefix())})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, object := range page.Contents {
			name, ok := strings.CutPrefix(aws.ToString(object.Key), o.listPrefix())
			if !ok {
				return errors.New("blob: listing escaped the selected prefix")
			}
			if err := visit(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkUpgradeLayoutNames refuses an object that is neither a manifest original
// nor a manifest copy. It runs only before the receipt exists, because the
// current runtime can write after the receipt.
func (o *ObjectStore) checkUpgradeLayoutNames(ctx context.Context, manifest UpgradeLayoutManifest) error {
	known := map[string]bool{}
	for _, object := range manifest.Objects {
		known[object.Name], known[object.Address] = true, true
	}
	return o.listUpgradeLayout(ctx, func(name string) error {
		if !known[name] {
			return fmt.Errorf("%w: %s is not in the manifest", ErrUpgradeLayoutConflict, name)
		}
		return nil
	})
}

// upgradeLayoutState is the observed size, digest, and identity of one object.
type upgradeLayoutState struct {
	present bool
	size    int64
	sha256  string
	etag    string
}

func (s upgradeLayoutState) equal(object UpgradeLayoutObject) bool {
	return s.present && s.size == object.Size && s.sha256 == object.SHA256
}

// upgradeLayoutState reads one object under the prefix and hashes its bytes.
func (o *ObjectStore) upgradeLayoutState(ctx context.Context, name string) (upgradeLayoutState, error) {
	result, err := o.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(o.objectKey(name))})
	if isAbsent(err) {
		return upgradeLayoutState{}, nil
	}
	if err != nil {
		return upgradeLayoutState{}, err
	}
	if result.ContentLength == nil || aws.ToString(result.ETag) == "" {
		return upgradeLayoutState{}, errors.Join(fmt.Errorf("blob: object %s has no length or identity", name), result.Body.Close())
	}
	size := *result.ContentLength
	hash := sha256.New()
	n, readErr := io.Copy(hash, &contextReader{ctx: ctx, r: io.LimitReader(result.Body, size+1)})
	if err := errors.Join(readErr, result.Body.Close()); err != nil {
		return upgradeLayoutState{}, err
	}
	if n != size {
		return upgradeLayoutState{}, fmt.Errorf("blob: object %s changed during the read", name)
	}
	return upgradeLayoutState{present: true, size: size, sha256: hex.EncodeToString(hash.Sum(nil)), etag: aws.ToString(result.ETag)}, nil
}

// copyUpgradeLayout creates destination with the bytes, content type, and user
// metadata of source. An existing destination stays as it is. The caller
// verifies the destination.
func (o *ObjectStore) copyUpgradeLayout(ctx context.Context, source, destination string) error {
	result, err := o.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(o.objectKey(source))})
	if isAbsent(err) {
		return fmt.Errorf("%w: %s and %s are both absent", ErrUpgradeLayoutConflict, source, destination)
	}
	if err != nil {
		return err
	}
	//nolint:staticcheck // The stable uploader copies the condition to multipart completion.
	_, err = o.uploader.Upload(ctx, &s3.PutObjectInput{
		Bucket: aws.String(o.bucket), Key: aws.String(o.objectKey(destination)), Body: &contextReader{ctx: ctx, r: result.Body},
		ContentType: result.ContentType, Metadata: result.Metadata, IfNoneMatch: aws.String("*"),
	})
	if err != nil && isPublicationConflict(err) {
		err = nil
	}
	return errors.Join(err, result.Body.Close())
}

// deleteUpgradeLayout deletes the named object of each manifest entry. It
// checks every present object against the manifest before it deletes any.
func (o *ObjectStore) deleteUpgradeLayout(ctx context.Context, manifest UpgradeLayoutManifest, name func(UpgradeLayoutObject) string) error {
	tags := make([]string, len(manifest.Objects))
	for i, object := range manifest.Objects {
		state, err := o.upgradeLayoutState(ctx, name(object))
		if err != nil {
			return err
		}
		if state.present && !state.equal(object) {
			return fmt.Errorf("%w: %s", ErrUpgradeLayoutConflict, name(object))
		}
		tags[i] = state.etag
	}
	for i, object := range manifest.Objects {
		if tags[i] != "" {
			if err := o.deleteUpgradeLayoutObject(ctx, name(object), tags[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

// deleteUpgradeLayoutObject deletes one object only at the observed identity.
func (o *ObjectStore) deleteUpgradeLayoutObject(ctx context.Context, name, etag string) error {
	_, err := o.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(o.objectKey(name)), IfMatch: aws.String(etag)})
	if isPublicationConflict(err) {
		return fmt.Errorf("%w: %s changed before its delete", ErrUpgradeLayoutConflict, name)
	}
	if err != nil && !isAbsent(err) {
		return err
	}
	return nil
}
