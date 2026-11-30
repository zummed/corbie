package client

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
)

// MinToken is the fewest characters a token a file holds may have: a
// shorter one is guessed.
const MinToken = 16

// CheckToken refuses a token that is too short to keep a caller out.
func CheckToken(token string) error {
	if len(token) < MinToken {
		return fmt.Errorf("a token has at least %d characters: a shorter one is guessed", MinToken)
	}
	return nil
}

// SameToken says whether the token a request shows is the one held. It
// takes the same time whether the one shown is nearly right or wholly
// wrong, and whatever its length: what is compared is a digest of each, and
// two digests are of one length. No token is the same as an empty one.
func SameToken(shown, held string) bool {
	a, b := sha256.Sum256([]byte(shown)), sha256.Sum256([]byte(held))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1 && held != ""
}
