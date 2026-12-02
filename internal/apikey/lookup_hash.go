package apikey

import (
	"crypto/sha256"
	"encoding/hex"
)

// LookupHash returns the stored lookup hash of a presented gateway token:
// the lowercase hex SHA-256 of the token text. A token holds 42 random
// base32 characters, so a fast hash is the correct index. It is not a
// password hash and does not need a work factor.
func LookupHash(token string) string {
	// codeql[go/weak-sensitive-data-hashing] Lookup index over a 42-character random token, not a password; a fast hash is correct.
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}
