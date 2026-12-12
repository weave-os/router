package auth

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	APITokenPrefixLen = 8
	APITokenSuffixLen = 4
)

const apiTokenDisplayMinLen = 2 * (APITokenPrefixLen + APITokenSuffixLen)

func HashAPIKeySHA256(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func APITokenDisplayParts(token string) (prefix, suffix string) {
	if len(token) < apiTokenDisplayMinLen {
		return "", ""
	}
	return token[:APITokenPrefixLen], token[len(token)-APITokenSuffixLen:]
}

func APITokenFingerprint(token string) (hashHex, prefix, suffix string) {
	prefix, suffix = APITokenDisplayParts(token)
	return HashAPIKeySHA256(token), prefix, suffix
}
