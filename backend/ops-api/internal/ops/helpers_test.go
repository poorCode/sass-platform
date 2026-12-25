package ops_test

import (
	"crypto/sha256"
	"encoding/hex"
)

func tokenHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
