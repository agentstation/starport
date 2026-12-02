package audit

import "crypto/sha256"

func fixture(input []byte) [32]byte {
	// codeql[go/weak-sensitive-data-hashing] Integrity hash over audit fields; no password reaches it.
	return sha256.Sum256(input)
}
