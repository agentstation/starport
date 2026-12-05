package upgrade

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/agentstation/starport/internal/storage"
)

func TestConvertClassifyV12(t *testing.T) {
	for _, test := range []struct {
		key    string
		prefix string
		action KeyAction
		found  bool
	}{
		{key: accountRecordPrefix + "acct_1", prefix: accountRecordPrefix, action: KeyConvert, found: true},
		{key: "account:v1:index:x", prefix: "account:v1:", action: KeyCopy, found: true},
		{key: "starport:v1:c3U1:cache:entry", prefix: responseCacheRule, action: KeyDrop, found: true},
		{key: "response:abc", prefix: "response:", action: KeyDrop, found: true},
		{key: v120RemoteHead, prefix: v120RemoteHead, action: KeyDrop, found: true},
		{key: "catalog_remote_generation:v1:index", found: false},
		{key: "unlisted:v1:x", found: false},
		{key: "starport:v1::cache:x", found: false},
		{key: "{starport:v1:c3U1:}kv:account:v1:x", found: false},
	} {
		rule, found := classify(test.key)
		if found != test.found || (found && (rule.Prefix != test.prefix || rule.Action != test.action)) {
			t.Errorf("classify(%q) = %+v, %v; want %q %s %v", test.key, rule, found, test.prefix, test.action, test.found)
		}
	}
}

// TestConvertTableV12 checks the two lists against each other: every copied
// or converted source row has an allowed output, and every refused row is an
// output-only prefix.
func TestConvertTableV12(t *testing.T) {
	seen := map[string]bool{}
	for _, rule := range sourceTable {
		if seen[rule.Prefix] {
			t.Errorf("the prefix table names %q twice", rule.Prefix)
		}
		seen[rule.Prefix] = true
		switch rule.Action {
		case KeyCopy:
			if !allowedOutput(rule.Prefix + "x") {
				t.Errorf("copied prefix %q is not an allowed output", rule.Prefix)
			}
		case KeyRefuse:
			if !slices.Contains(outputPrefixes, rule.Prefix) {
				t.Errorf("refused prefix %q is not an output-only prefix", rule.Prefix)
			}
		case KeyConvert, KeyDrop:
		default:
			t.Errorf("prefix %q has the unknown action %q", rule.Prefix, rule.Action)
		}
	}
	if allowedOutput("response:x") || allowedOutput("starport:v1:c3U1:cache:x") {
		t.Error("a dropped prefix is an allowed output")
	}
}

// v120RemoteHead is the remote catalog head key of v1.2.0
// (remoteCurrentGenerationKey in internal/catalog/generation_store.go).
const v120RemoteHead = "catalog_remote_generation:v1:current"

// TestConvertRouteV120RemoteHead checks that the v1.2.0 remote head drops and
// that the generation it names is copied. The head names a generation that
// the accepted pointer does not name, as when the remote head is ahead.
func TestConvertRouteV120RemoteHead(t *testing.T) {
	records := []storage.TransferRecord{
		{Key: "catalog_generation:v1:current", Value: []byte("gen-accepted")},
		{Key: "catalog_generation:v1:generation:gen-accepted", Value: []byte("{}")},
		{Key: "catalog_generation:v1:generation:gen-remote", Value: []byte("{}")},
		{Key: "catalog_generation:v1:chunk:abc", Value: []byte("chunk")},
		{Key: v120RemoteHead, Value: []byte("gen-remote")},
	}
	routed := route(records)
	if len(routed.refusals) != 0 {
		t.Fatalf("refusals = %+v, want none", routed.refusals)
	}
	if got := routed.counts[prefixRule{v120RemoteHead, KeyDrop}]; got != 1 {
		t.Fatalf("dropped remote heads = %d, want 1 (counts %v)", got, routed.counts)
	}
	var copied []string
	for _, record := range routed.copies {
		copied = append(copied, record.Key)
	}
	want := []string{
		"catalog_generation:v1:current",
		"catalog_generation:v1:generation:gen-accepted",
		"catalog_generation:v1:generation:gen-remote",
		"catalog_generation:v1:chunk:abc",
	}
	if !slices.Equal(copied, want) {
		t.Fatalf("copies = %q, want %q", copied, want)
	}
}

// TestConvertRouteV12RefusesByDigest checks that a refusal names a record by
// digests only, and that dropped records reach no converter.
func TestConvertRouteV12RefusesByDigest(t *testing.T) {
	records := []storage.TransferRecord{
		{Key: "unlisted:v1:secret-name", Value: []byte("v")},
		{Key: "starport:v1:c3U1:cache:entry", Value: []byte("cached")},
		{Key: "presets:v1:p", Value: []byte("{}")},
	}
	for _, prefix := range outputPrefixes {
		if rule, ok := classify(prefix + "x"); ok && rule.Action == KeyRefuse {
			records = append(records, storage.TransferRecord{Key: prefix + "x", Value: []byte("v")})
		}
	}
	routed := route(records)
	if want := len(records) - 2; len(routed.refusals) != want {
		t.Fatalf("refusals = %d, want %d", len(routed.refusals), want)
	}
	sum := sha256.Sum256([]byte("unlisted:v1:secret-name"))
	unlisted := slices.IndexFunc(routed.refusals, func(r Refusal) bool { return r.KeySHA256 == hex.EncodeToString(sum[:]) })
	if unlisted < 0 || !strings.Contains(routed.refusals[unlisted].Reason, "no row") {
		t.Fatalf("refusals %+v lack the unlisted key", routed.refusals)
	}
	for _, refusal := range routed.refusals {
		if strings.Contains(refusal.Reason, "secret-name") || len(refusal.RecordSHA256) != 64 {
			t.Fatalf("refusal %+v names the key or lacks the record digest", refusal)
		}
	}
	if len(routed.copies) != 1 || routed.copies[0].Key != "presets:v1:p" {
		t.Fatalf("copies = %+v, want only the preset", routed.copies)
	}
	if routed.counts[prefixRule{responseCacheRule, KeyDrop}] != 1 {
		t.Fatalf("counts %v lack the dropped cache key", routed.counts)
	}
	if _, err := convert(routed, nil, "op", v12Time); err == nil {
		t.Fatal("convert accepted a routing with refusals")
	}
}
