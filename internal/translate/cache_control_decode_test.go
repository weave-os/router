package translate

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnthropicCachePolicyRejectsTrailingJSON(t *testing.T) {
	for _, suffix := range []string{` null`, ` {"extra":true}`, ` invalid`} {
		t.Run(suffix, func(t *testing.T) {
			body := []byte(`{"messages":[],"scope":"test"}` + suffix)
			_, err := applyAnthropicCachePolicy(body, false)
			require.Error(t, err)
			_, err = applyAnthropicCachePolicy(body, true)
			require.Error(t, err)
			_, err = dropUnsupportedCacheControlFields(body, false, "")
			require.Error(t, err)
		})
	}
}
