package fixture

import "crypto/sha256"

func fixture(input []byte) [32]byte {
	return sha256.Sum256(input) // lgtm[go/weak-sensitive-data-hashing]
}
