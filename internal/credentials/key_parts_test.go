package credentials_test

import (
	"strings"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"

	"github.com/stretchr/testify/assert"
)

func TestKeyParts_LongKeyKeepsOnlyEnds(t *testing.T) {
	key := "sk-" + strings.Repeat("x", 40) + "tail"
	prefix, suffix := credentials.KeyParts([]byte(key))
	assert.Equal(t, key[:auth.APITokenPrefixLen], prefix)
	assert.Equal(t, key[len(key)-auth.APITokenSuffixLen:], suffix)
	assert.NotContains(t, prefix+suffix, strings.Repeat("x", 40))
}

func TestKeyParts_KeyTooShortToMaskHasNoDisplayParts(t *testing.T) {
	for _, key := range []string{
		"sk-1234",
		"sk-123456789",
		"sk-1234567890abc",
		"sk-1234567890abcdefghij",
	} {
		t.Run(key, func(t *testing.T) {
			prefix, suffix := credentials.KeyParts([]byte(key))
			assert.Empty(t, prefix, "a %d-character key must not expose a prefix", len(key))
			assert.Empty(t, suffix, "a %d-character key must not expose a suffix", len(key))
		})
	}
}

func TestKeyParts_ShortestMaskableKeyKeepsOnlyEnds(t *testing.T) {
	prefix, suffix := credentials.KeyParts([]byte("sk-1234567890abcdefghijk"))
	assert.Equal(t, "sk-12345", prefix)
	assert.Equal(t, "hijk", suffix)
}
