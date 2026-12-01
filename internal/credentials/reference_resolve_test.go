package credentials

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestResolveReferenceReadsOneValue holds the one-shot read a caller outside
// a provider profile uses: the env and file backends return the exact value,
// and an empty or unknown source fails with a classified error.
func TestResolveReferenceReadsOneValue(t *testing.T) {
	lookup := func(name string) (string, bool) {
		if name == "IDENTITY_SECRET" {
			return "from-env", true
		}
		return "", false
	}
	resolver := NewResolver(WithEnvironmentLookup(lookup))
	ctx := context.Background()

	parsed, err := ParseReference("env:IDENTITY_SECRET")
	if err != nil {
		t.Fatal(err)
	}
	value, err := resolver.ResolveReference(ctx, parsed)
	if err != nil || value != "from-env" {
		t.Fatalf("env reference = %q, %v", value, err)
	}

	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("from-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err = ParseReference("file:" + path)
	if err != nil {
		t.Fatal(err)
	}
	value, err = resolver.ResolveReference(ctx, parsed)
	if err != nil || value != "from-file" {
		t.Fatalf("file reference = %q, %v", value, err)
	}

	parsed, err = ParseReference("env:MISSING_SECRET")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveReference(ctx, parsed); !IsSourceError(err, SourceErrorNotConfigured) {
		t.Fatalf("missing env reference error = %v", err)
	}

	parsed, err = ParseReference("no-such-store:thing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveReference(ctx, parsed); !IsSourceError(err, SourceErrorInvalid) {
		t.Fatalf("unknown backend error = %v", err)
	}
}

// TestResolveReferenceReadsASecretManager holds the secret manager path: the
// default resolver registers every secret manager backend, and a field
// selector picks one value from the stored secret.
func TestResolveReferenceReadsASecretManager(t *testing.T) {
	defaults := NewResolver()
	for _, backend := range []ReferenceBackend{
		ReferenceBackendGCPStore, ReferenceBackendAzureVault, ReferenceBackendAWSStore,
		ReferenceBackendVault, ReferenceBackendOpenBao,
	} {
		if _, found := defaults.sources[backend]; !found {
			t.Fatalf("default resolver has no %s source", backend)
		}
	}

	var asked Reference
	resolver := NewResolver(WithReferenceSource(&testReferenceSource{
		backend: ReferenceBackendVault,
		resolve: func(_ context.Context, reference Reference) (SourceMaterial, error) {
			asked = reference
			return NewSourceMaterial(map[string]string{
				"client-secret": "from-vault", "other": "unused",
			}, "3", time.Time{}, nil), nil
		},
	}))
	parsed, err := ParseReference("vault:secret/data/identity#client-secret")
	if err != nil {
		t.Fatal(err)
	}
	value, err := resolver.ResolveReference(context.Background(), parsed)
	if err != nil || value != "from-vault" {
		t.Fatalf("vault reference = %q, %v", value, err)
	}
	if asked.backend != ReferenceBackendVault {
		t.Fatalf("source saw backend %q", asked.backend)
	}

	parsed, err = ParseReference("vault:secret/data/identity#missing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveReference(context.Background(), parsed); !IsSourceError(err, SourceErrorNotConfigured) {
		t.Fatalf("missing field error = %v", err)
	}
}
