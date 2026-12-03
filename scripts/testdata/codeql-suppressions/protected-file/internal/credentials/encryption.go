package credentials

import "crypto/sha256"

func fixture(input []byte) [32]byte {
	// codeql[go/weak-sensitive-data-hashing] This reason does not make a real finding safe.
	return sha256.Sum256(input)
}
