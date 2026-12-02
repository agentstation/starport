package fixture

import "crypto/sha256"

func fixture(input []byte) [32]byte {
	// CodeQL[go/weak-sensitive-data-hashing]
	return sha256.Sum256(input)
}
