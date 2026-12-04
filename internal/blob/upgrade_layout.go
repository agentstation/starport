package blob

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"hash"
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

// UpgradeLayoutObject is one v1.2.1 object and its publication address.
//
// Name is the object name under the configured prefix as v1.2.1 wrote it. It
// is a flat key, which is also the logical key that the file and job records
// hold. Address is the retained address of that key, where the current runtime
// reads it with ReadPublished. Publication is true: the address holds the live
// envelope and the live metadata before the payload, as Publish writes it. Size
// and SHA256 describe the payload, which is the original bytes that the plan
// read.
type UpgradeLayoutObject struct {
	Name        string `json:"name"`
	Address     string `json:"address"`
	Publication bool   `json:"publication"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

// UpgradeLayoutManifest lists every object that a layout upgrade moves.
//
// Objects is sorted by name. SHA256 is the digest of the canonical JSON of
// Objects, so it covers each field of each object. The caller persists the
// manifest before the first call to UpgradeLayout, because UpgradeLayout
// deletes the original objects and only the manifest can restore their names.
type UpgradeLayoutManifest struct {
	Objects []UpgradeLayoutObject `json:"objects"`
	SHA256  string                `json:"sha256"`
}

// PlanUpgradeLayout reads a v1.2.1 object store prefix and returns the
// manifest of its layout upgrade. It changes no object.
//
// It maps each flat object name to the retained address of the same key. It
// refuses a prefix that already holds the layout receipt, and it refuses an
// object name that is not a v1.2.1 name, with the name in the error. v1.2.1
// wrote only flat names, so a name under the retained namespace refuses. The
// caller must fence every writer of the prefix before the plan.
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
		address, err := upgradeLayoutAddress(name)
		if err != nil {
			return fmt.Errorf("blob: layout upgrade refuses the object %q: %w", name, err)
		}
		state, err := store.upgradeLayoutState(ctx, name, false)
		if err != nil {
			return err
		}
		if !state.present {
			return fmt.Errorf("%w: %s disappeared during the plan", ErrUpgradeLayoutConflict, name)
		}
		objects = append(objects, UpgradeLayoutObject{Name: name, Address: address, Publication: true, Size: state.size, SHA256: state.sha256})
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

// UpgradeLayout moves each manifest object to its publication address.
//
// When the publication is absent, it streams the original into a conditional
// upload of the live envelope, the payload, and the live metadata, which is the
// object that Publish writes. The upload fails, and no object appears, when the
// original differs from the manifest. It then verifies the envelope, the
// metadata, and the payload size and digest of each publication. Any other
// object at the address refuses. Before the receipt exists, an object name
// outside the manifest refuses. It then writes the layout receipt, which
// permits the current runtime to open the prefix and read each key with
// ReadPublished. Last, it deletes each original. It checks every original
// against the manifest before it deletes any.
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
		state, err := store.upgradeLayoutState(ctx, object.Address, true)
		if err != nil {
			return err
		}
		if !state.present {
			if err := store.publishUpgradeLayout(ctx, object); err != nil {
				return err
			}
			if state, err = store.upgradeLayoutState(ctx, object.Address, true); err != nil {
				return err
			}
		}
		if !state.equal(object) {
			return fmt.Errorf("%w: the publication of %s at %s", ErrUpgradeLayoutConflict, object.Name, object.Address)
		}
	}
	_, err = store.client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(store.objectKey(blobLayoutKey)), Body: strings.NewReader(blobLayoutVersion), IfNoneMatch: aws.String("*")})
	if err != nil && !isPublicationConflict(err) {
		return err
	}
	if err := store.readLayout(ctx); err != nil {
		return err
	}
	return store.deleteUpgradeLayoutOriginals(ctx, manifest)
}

// RollbackUpgradeLayout gives a v1.2.1 object store prefix back its original
// objects.
//
// It restores each absent original from the payload of its publication: the
// plain bytes with no envelope and no publication metadata, as v1.2.1 wrote
// them. The upload fails, and no original appears, when the payload differs
// from the manifest. It then verifies each original. An original with other
// bytes refuses. It checks every publication against the manifest, deletes the
// layout receipt, and then deletes each publication at the identity that it
// observed, and nothing else. A rerun after a crash at any step completes the
// rollback. A rerun after completion changes nothing.
//
// The rollback deletes retained objects, which no runtime path does. That is
// safe only before the operator approves the upgrade: until then, no runtime
// has opened the prefix with the layout receipt, so no file or job record
// refers to a publication that the upgrade did not create, and each deleted
// publication has its original back at its flat name. After approval, the
// current runtime writes and retires publications, and a rollback is not
// supported.
func RollbackUpgradeLayout(ctx context.Context, store *ObjectStore, manifest UpgradeLayoutManifest) error {
	if store == nil {
		return errors.New("blob: layout rollback requires object storage")
	}
	if err := manifest.check(); err != nil {
		return err
	}
	for _, object := range manifest.Objects {
		state, err := store.upgradeLayoutState(ctx, object.Name, false)
		if err != nil {
			return err
		}
		if !state.present {
			if err := store.restoreUpgradeLayout(ctx, object); err != nil {
				return err
			}
			if state, err = store.upgradeLayoutState(ctx, object.Name, false); err != nil {
				return err
			}
		}
		if !state.equal(object) {
			return fmt.Errorf("%w: the original %s", ErrUpgradeLayoutConflict, object.Name)
		}
	}
	publications := map[string]upgradeLayoutState{}
	for _, object := range manifest.Objects {
		state, err := store.upgradeLayoutState(ctx, object.Address, true)
		if err != nil {
			return err
		}
		if state.present && !state.equal(object) {
			return fmt.Errorf("%w: the publication of %s at %s", ErrUpgradeLayoutConflict, object.Name, object.Address)
		}
		publications[object.Address] = state
	}
	// The receipt goes first. A crash before the last publication is gone then
	// leaves a prefix that the current runtime refuses to open.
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
		if state := publications[object.Address]; state.present {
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
		address, err := upgradeLayoutAddress(object.Name)
		if err != nil || address != object.Address || !object.Publication || object.Size < 0 || !activationDigest(object.SHA256) {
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

// upgradeLayoutAddress maps a v1.2.1 object name to the retained address of the
// same key. v1.2.1 wrote each object with Put at its key, and its ValidateKey,
// which is the same as the current one, refuses a path separator. So a v1.2.1
// name is a flat key, and a name with a separator was not written by v1.2.1.
func upgradeLayoutAddress(name string) (string, error) {
	if err := ValidateKey(name); err != nil {
		return "", err
	}
	return blobAddress(retainedDir, name), nil
}

// checkUpgradeLayoutNames refuses an object that is neither a manifest original
// nor a manifest publication. It runs only before the receipt exists, because the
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

// upgradeLayoutState is the observed payload size, payload digest, and identity
// of one object.
type upgradeLayoutState struct {
	present bool
	size    int64
	sha256  string
	etag    string
}

func (s upgradeLayoutState) equal(object UpgradeLayoutObject) bool {
	return s.present && s.size == object.Size && s.sha256 == object.SHA256
}

// upgradeLayoutState reads one object under the prefix and hashes its payload.
// The payload of an original is its plain bytes. The payload of a publication
// follows the live envelope, and a publication without the live metadata or
// the live envelope refuses with ErrUpgradeLayoutConflict.
func (o *ObjectStore) upgradeLayoutState(ctx context.Context, name string, publication bool) (upgradeLayoutState, error) {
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
	size, body := *result.ContentLength, io.Reader(result.Body)
	if publication {
		if body, err = openUpgradePublication(name, result); err != nil {
			return upgradeLayoutState{}, errors.Join(err, result.Body.Close())
		}
		size -= int64(len(liveEnvelope))
	}
	hash := sha256.New()
	n, readErr := io.Copy(hash, &contextReader{ctx: ctx, r: io.LimitReader(body, size+1)})
	if err := errors.Join(readErr, result.Body.Close()); err != nil {
		return upgradeLayoutState{}, err
	}
	if n != size {
		return upgradeLayoutState{}, fmt.Errorf("blob: object %s changed during the read", name)
	}
	return upgradeLayoutState{present: true, size: size, sha256: hex.EncodeToString(hash.Sum(nil)), etag: aws.ToString(result.ETag)}, nil
}

// openUpgradePublication requires the live metadata and the live envelope at a
// publication address, and returns the reader of the payload after the
// envelope. Any other object refuses with ErrUpgradeLayoutConflict.
func openUpgradePublication(address string, result *s3.GetObjectOutput) (io.Reader, error) {
	if result.Metadata[retainedObjectMetadataKey] != liveObjectMetadata || aws.ToInt64(result.ContentLength) < int64(len(liveEnvelope)) {
		return nil, fmt.Errorf("%w: %s is not a live publication", ErrUpgradeLayoutConflict, address)
	}
	var header [len(liveEnvelope)]byte
	if _, err := io.ReadFull(result.Body, header[:]); err != nil {
		return nil, err
	}
	if string(header[:]) != liveEnvelope {
		return nil, fmt.Errorf("%w: %s has no live envelope", ErrUpgradeLayoutConflict, address)
	}
	return result.Body, nil
}

// publishUpgradeLayout creates the publication of one original at its
// address. An existing publication stays as it is, and the caller verifies it.
func (o *ObjectStore) publishUpgradeLayout(ctx context.Context, object UpgradeLayoutObject) error {
	result, err := o.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(o.objectKey(object.Name))})
	if isAbsent(err) {
		return fmt.Errorf("%w: %s and %s are both absent", ErrUpgradeLayoutConflict, object.Name, object.Address)
	}
	if err != nil {
		return err
	}
	payload := newUpgradeLayoutReader(result.Body, object, object.Name)
	return errors.Join(o.createUpgradeLayout(ctx, &s3.PutObjectInput{
		Key: aws.String(o.objectKey(object.Address)), Body: io.MultiReader(strings.NewReader(liveEnvelope), payload),
		Metadata: map[string]string{retainedObjectMetadataKey: liveObjectMetadata},
	}), result.Body.Close())
}

// restoreUpgradeLayout creates one original from the payload of its
// publication, with no envelope and no metadata. An existing original stays as
// it is, and the caller verifies it.
func (o *ObjectStore) restoreUpgradeLayout(ctx context.Context, object UpgradeLayoutObject) error {
	result, err := o.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(o.objectKey(object.Address))})
	if isAbsent(err) {
		return fmt.Errorf("%w: %s and %s are both absent", ErrUpgradeLayoutConflict, object.Address, object.Name)
	}
	if err != nil {
		return err
	}
	body, err := openUpgradePublication(object.Address, result)
	if err != nil {
		return errors.Join(err, result.Body.Close())
	}
	payload := newUpgradeLayoutReader(body, object, object.Address)
	return errors.Join(o.createUpgradeLayout(ctx, &s3.PutObjectInput{Key: aws.String(o.objectKey(object.Name)), Body: payload}), result.Body.Close())
}

// createUpgradeLayout uploads an object only when its key is unused. S3
// conditional creation makes a single-part or multipart upload appear whole or
// not at all, so a crash during the upload leaves no object at the key. A key
// that is already used stays as it is.
func (o *ObjectStore) createUpgradeLayout(ctx context.Context, input *s3.PutObjectInput) error {
	input.Bucket, input.IfNoneMatch = aws.String(o.bucket), aws.String("*")
	input.Body = &contextReader{ctx: ctx, r: input.Body}
	//nolint:staticcheck // The stable uploader copies the condition to multipart completion.
	_, err := o.uploader.Upload(ctx, input)
	if err != nil && !isPublicationConflict(err) {
		return uploadError(err)
	}
	return nil
}

// upgradeLayoutReader passes the payload of one manifest object and fails the
// read when the bytes differ from the manifest. The upload that reads the
// failure stops before it completes, so no object with other bytes appears.
type upgradeLayoutReader struct {
	r      io.Reader
	object UpgradeLayoutObject
	source string
	hash   hash.Hash
	n      int64
}

func newUpgradeLayoutReader(r io.Reader, object UpgradeLayoutObject, source string) *upgradeLayoutReader {
	return &upgradeLayoutReader{r: r, object: object, source: source, hash: sha256.New()}
}

func (r *upgradeLayoutReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.hash.Write(p[:n])
	r.n += int64(n)
	if r.n > r.object.Size || errors.Is(err, io.EOF) && (r.n != r.object.Size || hex.EncodeToString(r.hash.Sum(nil)) != r.object.SHA256) {
		return n, fmt.Errorf("%w: %s differs from the manifest", ErrUpgradeLayoutConflict, r.source)
	}
	return n, err
}

// deleteUpgradeLayoutOriginals deletes the original of each manifest object.
// It checks every present original against the manifest before it deletes any.
func (o *ObjectStore) deleteUpgradeLayoutOriginals(ctx context.Context, manifest UpgradeLayoutManifest) error {
	tags := make([]string, len(manifest.Objects))
	for i, object := range manifest.Objects {
		state, err := o.upgradeLayoutState(ctx, object.Name, false)
		if err != nil {
			return err
		}
		if state.present && !state.equal(object) {
			return fmt.Errorf("%w: %s", ErrUpgradeLayoutConflict, object.Name)
		}
		tags[i] = state.etag
	}
	for i, object := range manifest.Objects {
		if tags[i] != "" {
			if err := o.deleteUpgradeLayoutObject(ctx, object.Name, tags[i]); err != nil {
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
