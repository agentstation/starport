package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	//nolint:staticcheck // The blob package uses the stable uploader. See objectstore.go.
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
	"github.com/stretchr/testify/require"
)

// upgradeLayoutFixture holds the four flat objects that v1.2.1 wrote in the
// upgrade fixture, keyed by object name.
func upgradeLayoutFixture(t *testing.T) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("testdata", "upgrade-layout"))
	require.NoError(t, err)
	objects := map[string][]byte{}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join("testdata", "upgrade-layout", entry.Name()))
		require.NoError(t, err)
		objects[entry.Name()] = data
	}
	require.Len(t, objects, 4)
	return objects
}

// seedUpgradeLayout writes each object at its flat name, as v1.2.1 does.
func seedUpgradeLayout(t *testing.T, store *ObjectStore, objects map[string][]byte) {
	t.Helper()
	for name, data := range objects {
		_, err := store.client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(store.objectKey(name)), Body: bytes.NewReader(data)})
		require.NoError(t, err)
	}
}

// flatDigests is the listing that a v1.2.1 prefix with these objects has.
func flatDigests(objects map[string][]byte) map[string]string {
	digests := map[string]string{}
	for name, data := range objects {
		digests[name] = fmt.Sprintf("%d %s ", len(data), blobDigest(data))
	}
	return digests
}

// upgradedDigests is the listing after a complete layout upgrade: the receipt
// and, at the retained address of each key, the object that Publish writes.
func upgradedDigests(objects map[string][]byte) map[string]string {
	digests := map[string]string{blobLayoutKey: fmt.Sprintf("%d %s ", len(blobLayoutVersion), blobDigest([]byte(blobLayoutVersion)))}
	for name, data := range objects {
		published := append([]byte(liveEnvelope), data...)
		digests[blobAddress(retainedDir, name)] = fmt.Sprintf("%d %s %s", len(published), blobDigest(published), liveObjectMetadata)
	}
	return digests
}

// checkUpgradedReads opens a new handle and reads each object at its logical
// key as the current files and jobs services do: ReadPublished for the bytes
// and StatPublished for the size.
func checkUpgradedReads(t *testing.T, store *ObjectStore, objects map[string][]byte) {
	t.Helper()
	opened := reopenObjects(t, store)
	require.NoError(t, opened.checkPopulatedLayout(t.Context()))
	for name, data := range objects {
		reader, err := opened.ReadPublished(t.Context(), name)
		require.NoError(t, err, name)
		read, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
		require.Equal(t, data, read, name)
		info, err := opened.StatPublished(t.Context(), name)
		require.NoError(t, err, name)
		require.Equal(t, Info{Key: name, Size: int64(len(data))}, info)
	}
}

func TestUpgradeLayoutReadsPublishedFixture(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
	checkUpgradedReads(t, store, objects)
}

// planUpgradeLayout seeds the fixture and returns its manifest.
func planUpgradeLayout(t *testing.T) (*ObjectStore, map[string][]byte, UpgradeLayoutManifest) {
	t.Helper()
	store := snapshotObjects(t)
	objects := upgradeLayoutFixture(t)
	seedUpgradeLayout(t, store, objects)
	manifest, err := PlanUpgradeLayout(t.Context(), store)
	require.NoError(t, err)
	require.Len(t, manifest.Objects, len(objects))
	return store, objects, manifest
}

var errUpgradeLayoutStop = errors.New("test: the process stopped")

// stopUpgradeLayout returns a handle on the same prefix that stops before the
// call to operation after count earlier calls succeed. The stop models a
// process that ends at that point. Production code has no hook for it.
func stopUpgradeLayout(store *ObjectStore, operation string, count int) *ObjectStore {
	calls := 0
	client := s3.New(store.client.Options(), func(o *s3.Options) {
		o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
			return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("UpgradeLayoutStop", func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
				if awsmiddleware.GetOperationName(ctx) == operation {
					if calls == count {
						return middleware.InitializeOutput{}, middleware.Metadata{}, errUpgradeLayoutStop
					}
					calls++
				}
				return next.HandleInitialize(ctx, in)
			}), middleware.After)
		})
	})
	//nolint:staticcheck // See the import comment.
	return &ObjectStore{client: client, uploader: manager.NewUploader(client), bucket: store.bucket, prefix: store.prefix}
}

func TestUpgradeLayoutFailBeforeOnFixture(t *testing.T) {
	store := snapshotObjects(t)
	seedUpgradeLayout(t, store, upgradeLayoutFixture(t))
	require.ErrorIs(t, store.checkPopulatedLayout(t.Context()), ErrLayoutMigrationRequired)
	_, err := reopenObjects(t, store).ReadPublished(t.Context(), "e702dc55fb9a42b5844fb48fbe1795d7")
	require.ErrorIs(t, err, ErrLayoutMigrationRequired)
	_, err = reopenObjects(t, store).StatPublished(t.Context(), "e702dc55fb9a42b5844fb48fbe1795d7")
	require.ErrorIs(t, err, ErrLayoutMigrationRequired)
}

func TestUpgradeLayoutMovesFixture(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	for _, object := range manifest.Objects {
		data := objects[object.Name]
		require.Equal(t, int64(len(data)), object.Size)
		require.Equal(t, blobDigest(data), object.SHA256)
	}
	require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
	require.Equal(t, upgradedDigests(objects), currentDigests(t, store))
	checkUpgradedReads(t, store, objects)

	// A second call changes no object, version, or delete marker.
	before := objectListing(t, store)
	require.NoError(t, UpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
	require.Equal(t, before, objectListing(t, store))

	// The normal capture and the populated restore claim accept the prefix.
	capture := capturePopulated(t, reopenObjects(t, store))
	require.Equal(t, int64(len(objects)), capture.snapshot.Objects)
	require.Equal(t, int64(0), capture.snapshot.Retired)
	require.NoError(t, capture.claim(t, reopenObjects(t, store), adoptionOperation))
}

func TestUpgradeLayoutPlanRefusesRetainedName(t *testing.T) {
	store := snapshotObjects(t)
	seedUpgradeLayout(t, store, upgradeLayoutFixture(t))
	name := retainedDir + "/e702dc55fb9a42b5844fb48fbe1795d7"
	seedUpgradeLayout(t, store, map[string][]byte{name: []byte("v1.2.1 cannot write this name")})
	_, err := PlanUpgradeLayout(t.Context(), store)
	require.ErrorContains(t, err, fmt.Sprintf("%q", name))
	require.ErrorIs(t, err, ErrInvalidKey)
}

func TestUpgradeLayoutRefusesForeignObject(t *testing.T) {
	store := snapshotObjects(t)
	seedUpgradeLayout(t, store, upgradeLayoutFixture(t))
	foreign := map[string][]byte{"notes/readme.txt": []byte("not a v1.2.1 object")}
	seedUpgradeLayout(t, store, foreign)
	_, err := PlanUpgradeLayout(t.Context(), store)
	require.ErrorContains(t, err, `"notes/readme.txt"`)
	require.ErrorIs(t, err, ErrInvalidKey)
}

func TestUpgradeLayoutRefusesObjectOutsideManifest(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	late := map[string][]byte{"0123456789abcdef0123456789abcdef": []byte("written after the plan")}
	seedUpgradeLayout(t, store, late)
	before := objectListing(t, store)
	err := UpgradeLayout(t.Context(), store, manifest)
	require.ErrorIs(t, err, ErrUpgradeLayoutConflict)
	require.ErrorContains(t, err, "0123456789abcdef0123456789abcdef")
	require.Equal(t, before, objectListing(t, store))
	require.Len(t, objects, 4)
}

func TestUpgradeLayoutRefusesChangedPublication(t *testing.T) {
	for name, object := range map[string]struct {
		body     func([]byte) []byte
		metadata map[string]string
	}{
		"no envelope":     {func(data []byte) []byte { return data }, map[string]string{retainedObjectMetadataKey: liveObjectMetadata}},
		"no metadata":     {func(data []byte) []byte { return append([]byte(liveEnvelope), data...) }, nil},
		"retired marker":  {func([]byte) []byte { return []byte(retiredEnvelope) }, map[string]string{retainedObjectMetadataKey: liveObjectMetadata}},
		"wrong envelope":  {func(data []byte) []byte { return append([]byte("SPBLOB1X"), data...) }, map[string]string{retainedObjectMetadataKey: liveObjectMetadata}},
		"short object":    {func([]byte) []byte { return []byte("SPB") }, map[string]string{retainedObjectMetadataKey: liveObjectMetadata}},
		"other payload":   {func([]byte) []byte { return []byte(liveEnvelope + "other bytes") }, map[string]string{retainedObjectMetadataKey: liveObjectMetadata}},
		"retired payload": {func(data []byte) []byte { return append([]byte(liveEnvelope), data...) }, map[string]string{retainedObjectMetadataKey: retiredObjectMetadata}},
	} {
		t.Run(name, func(t *testing.T) {
			store, objects, manifest := planUpgradeLayout(t)
			first := manifest.Objects[0]
			_, err := store.client.PutObject(t.Context(), &s3.PutObjectInput{
				Bucket: aws.String(store.bucket), Key: aws.String(store.objectKey(first.Address)),
				Body: bytes.NewReader(object.body(objects[first.Name])), Metadata: object.metadata,
			})
			require.NoError(t, err)
			before := objectListing(t, store)
			err = UpgradeLayout(t.Context(), store, manifest)
			require.ErrorIs(t, err, ErrUpgradeLayoutConflict)
			require.ErrorContains(t, err, first.Address)
			require.Equal(t, before, objectListing(t, store))
			digests := currentDigests(t, store)
			require.NotContains(t, digests, blobLayoutKey)
			for name := range objects {
				require.Contains(t, digests, name)
			}
			// A rollback refuses too, so the operator inspects the object.
			require.ErrorIs(t, RollbackUpgradeLayout(t.Context(), store, manifest), ErrUpgradeLayoutConflict)
			require.Equal(t, before, objectListing(t, store))
		})
	}
}

func TestUpgradeLayoutRefusesChangedOriginal(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	first := manifest.Objects[0]
	changed := bytes.Clone(objects[first.Name])
	changed[0] ^= 1
	seedUpgradeLayout(t, store, map[string][]byte{first.Name: changed})
	err := UpgradeLayout(t.Context(), store, manifest)
	require.ErrorIs(t, err, ErrUpgradeLayoutConflict)
	require.ErrorContains(t, err, first.Name)
	digests := currentDigests(t, store)
	require.NotContains(t, digests, first.Address)
	require.NotContains(t, digests, blobLayoutKey)
	for name := range objects {
		require.Contains(t, digests, name)
	}
}

func TestUpgradeLayoutMovesMultipartObject(t *testing.T) {
	store := snapshotObjects(t)
	// The uploader sends an object above its 5 MiB part size in parts.
	large := []byte(strings.Repeat("v1.2.1 multipart payload ", 300000))
	objects := map[string][]byte{"0123456789abcdef0123456789abcdef": large}
	seedUpgradeLayout(t, store, objects)
	manifest, err := PlanUpgradeLayout(t.Context(), store)
	require.NoError(t, err)

	// A changed original fails its upload, and no publication appears.
	changed := bytes.Clone(large)
	changed[len(changed)-1] ^= 1
	seedUpgradeLayout(t, store, map[string][]byte{"0123456789abcdef0123456789abcdef": changed})
	require.ErrorIs(t, UpgradeLayout(t.Context(), store, manifest), ErrUpgradeLayoutConflict)
	require.NotContains(t, currentDigests(t, store), manifest.Objects[0].Address)
	seedUpgradeLayout(t, store, objects)

	// A stop before the upload completes leaves no publication, and a rerun
	// completes the move.
	require.ErrorIs(t, UpgradeLayout(t.Context(), stopUpgradeLayout(store, "CompleteMultipartUpload", 0), manifest), errUpgradeLayoutStop)
	require.Equal(t, flatDigests(objects), currentDigests(t, store))

	require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
	require.Equal(t, upgradedDigests(objects), currentDigests(t, store))
	checkUpgradedReads(t, store, objects)
	require.NoError(t, RollbackUpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
	require.Equal(t, flatDigests(objects), currentDigests(t, store))
}

func TestUpgradeLayoutRefusesAlteredManifest(t *testing.T) {
	name := "e702dc55fb9a42b5844fb48fbe1795d7"
	objects := []UpgradeLayoutObject{{Name: name, Address: blobAddress(retainedDir, name), Publication: true, Size: 26, SHA256: "4ae82f9686e241576e8e25d73bc5df23e6483e3e0e237ce18a6b6d7325c3120d"}}
	digest, err := upgradeLayoutDigest(objects)
	require.NoError(t, err)
	require.NoError(t, UpgradeLayoutManifest{Objects: objects, SHA256: digest}.check())
	empty, err := upgradeLayoutDigest(nil)
	require.NoError(t, err)
	require.NoError(t, UpgradeLayoutManifest{SHA256: empty}.check())

	// The digest covers each field.
	altered := slices.Clone(objects)
	altered[0].Publication = false
	alteredDigest, err := upgradeLayoutDigest(altered)
	require.NoError(t, err)
	require.NotEqual(t, digest, alteredDigest)

	// Each other change recomputes the digest, so check refuses the object
	// itself and not only the digest.
	for name, change := range map[string]func(*UpgradeLayoutManifest){
		"negative size":    func(m *UpgradeLayoutManifest) { m.Objects[0].Size = -1 },
		"mutable address":  func(m *UpgradeLayoutManifest) { m.Objects[0].Address = blobAddress(objectsDir, m.Objects[0].Name) },
		"other address":    func(m *UpgradeLayoutManifest) { m.Objects[0].Address = blobAddress(retainedDir, "other") },
		"not publication":  func(m *UpgradeLayoutManifest) { m.Objects[0].Publication = false },
		"retained name":    func(m *UpgradeLayoutManifest) { m.Objects[0].Name = retainedDir + "/" + m.Objects[0].Name },
		"invalid digest":   func(m *UpgradeLayoutManifest) { m.Objects[0].SHA256 = "not a digest" },
		"duplicate object": func(m *UpgradeLayoutManifest) { m.Objects = append(m.Objects, m.Objects[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			manifest := UpgradeLayoutManifest{Objects: slices.Clone(objects)}
			change(&manifest)
			manifest.SHA256, err = upgradeLayoutDigest(manifest.Objects)
			require.NoError(t, err)
			require.Error(t, manifest.check())
		})
	}
	t.Run("digest", func(t *testing.T) {
		require.Error(t, UpgradeLayoutManifest{Objects: slices.Clone(objects), SHA256: empty}.check())
		require.Error(t, UpgradeLayoutManifest{Objects: altered, SHA256: digest}.check())
	})
}

func TestUpgradeLayoutResumesAfterStop(t *testing.T) {
	for name, stop := range map[string]struct {
		operation string
		count     int
	}{
		"half the publications": {"PutObject", 2},
		"before the receipt":    {"PutObject", 4},
		"after the receipt":     {"DeleteObject", 0},
		"half the deletes":      {"DeleteObject", 2},
	} {
		t.Run(name, func(t *testing.T) {
			store, objects, manifest := planUpgradeLayout(t)
			err := UpgradeLayout(t.Context(), stopUpgradeLayout(store, stop.operation, stop.count), manifest)
			require.ErrorIs(t, err, errUpgradeLayoutStop)
			require.NotEqual(t, upgradedDigests(objects), currentDigests(t, store))
			require.NoError(t, UpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
			require.Equal(t, upgradedDigests(objects), currentDigests(t, store))
			checkUpgradedReads(t, store, objects)
			before := objectListing(t, store)
			require.NoError(t, UpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
			require.Equal(t, before, objectListing(t, store))
		})
	}
}

func TestUpgradeLayoutRollback(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
	require.NoError(t, RollbackUpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
	require.Equal(t, flatDigests(objects), currentDigests(t, store))
	// v1.2.1 reads each object at its flat name: the plain bytes with no
	// envelope and no publication metadata.
	for name, data := range objects {
		result, err := store.client.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(store.objectKey(name))})
		require.NoError(t, err)
		read, err := io.ReadAll(result.Body)
		require.NoError(t, err)
		require.NoError(t, result.Body.Close())
		require.Equal(t, data, read)
		require.Empty(t, result.Metadata)
	}
	require.ErrorIs(t, reopenObjects(t, store).checkPopulatedLayout(t.Context()), ErrLayoutMigrationRequired)
	before := objectListing(t, store)
	require.NoError(t, RollbackUpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
	require.Equal(t, before, objectListing(t, store))
}

func TestUpgradeLayoutRollbackResumesAfterStop(t *testing.T) {
	for name, stop := range map[string]struct {
		operation string
		count     int
	}{
		"half the originals":    {"PutObject", 2},
		"after the receipt":     {"DeleteObject", 1},
		"half the publications": {"DeleteObject", 3},
	} {
		t.Run(name, func(t *testing.T) {
			store, objects, manifest := planUpgradeLayout(t)
			require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
			err := RollbackUpgradeLayout(t.Context(), stopUpgradeLayout(store, stop.operation, stop.count), manifest)
			require.ErrorIs(t, err, errUpgradeLayoutStop)
			require.NotEqual(t, flatDigests(objects), currentDigests(t, store))
			require.NoError(t, RollbackUpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
			require.Equal(t, flatDigests(objects), currentDigests(t, store))
		})
	}
}

func TestUpgradeLayoutRollbackBeforeCompletion(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	err := UpgradeLayout(t.Context(), stopUpgradeLayout(store, "DeleteObject", 2), manifest)
	require.ErrorIs(t, err, errUpgradeLayoutStop)
	require.NoError(t, RollbackUpgradeLayout(t.Context(), reopenObjects(t, store), manifest))
	require.Equal(t, flatDigests(objects), currentDigests(t, store))
}

func TestUpgradeLayoutAfterRollbackAndNewWrite(t *testing.T) {
	store, objects, manifest := planUpgradeLayout(t)
	require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
	require.NoError(t, RollbackUpgradeLayout(t.Context(), store, manifest))
	// v1.2.1 runs again and writes one more flat object.
	late := map[string][]byte{"0123456789abcdef0123456789abcdef": []byte("written by v1.2.1 after the rollback")}
	seedUpgradeLayout(t, store, late)
	maps.Copy(objects, late)

	opened := reopenObjects(t, store)
	again, err := PlanUpgradeLayout(t.Context(), opened)
	require.NoError(t, err)
	require.Len(t, again.Objects, 5)
	require.NotEqual(t, manifest.SHA256, again.SHA256)
	require.NoError(t, UpgradeLayout(t.Context(), opened, again))
	require.Equal(t, upgradedDigests(objects), currentDigests(t, store))
	checkUpgradedReads(t, store, objects)
	_, err = Backup(t.Context(), reopenObjects(t, store), filepath.Join(snapshotDirectory(t), "after.tar"))
	require.NoError(t, err)
}

func TestUpgradeLayoutPlanRefusesPortablePrefix(t *testing.T) {
	store, _, manifest := planUpgradeLayout(t)
	require.NoError(t, UpgradeLayout(t.Context(), store, manifest))
	_, err := PlanUpgradeLayout(t.Context(), reopenObjects(t, store))
	require.ErrorContains(t, err, "already uses the portable layout")
}
