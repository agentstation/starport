package apikey

import "testing"

// TestLookupHashIsHexSHA256 pins the lookup index format. The issuer
// stores this value, and the bearer and SCIM checks look a token up by it,
// so a change here orphans every issued key.
func TestLookupHashIsHexSHA256(t *testing.T) {
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := LookupHash("abc"); got != want {
		t.Fatalf("LookupHash(abc) = %q, want %q", got, want)
	}
}
