package fixture

import "crypto/sha256"

func fixture(input []byte) [32]byte {
	// codeql[go/weak-sensitive-data-hashing integrity hash without a closing bracket
	return sha256.Sum256(input)
}
