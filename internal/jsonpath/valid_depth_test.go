package jsonpath_test

import (
	"encoding/json"
	"strings"
	"testing"

	"weave-os/router/internal/jsonpath"

	"github.com/stretchr/testify/require"
)

func TestValidBytesWithinMatchesTheStandardDepthLimit(t *testing.T) {
	const standardLimit = 10_000
	for _, levels := range []int{1, 2, standardLimit - 1, standardLimit, standardLimit + 1, standardLimit + 2} {
		for _, nesting := range [][2]string{{"[", "]"}, {`{"a":`, "}"}} {
			for _, innermost := range []string{"[]", "{}", "[1]", `{"a":1}`} {
				document := []byte(strings.Repeat(nesting[0], levels-1) + innermost + strings.Repeat(nesting[1], levels-1))
				require.Equal(t, json.Valid(document), jsonpath.ValidBytesWithin(document, standardLimit), "%d levels of %s around %s", levels, nesting[0], innermost)
				require.True(t, jsonpath.ValidBytes(document))
			}
		}
	}
	require.False(t, jsonpath.ValidBytesWithin([]byte(`[1,[2],[[3]]]`), 2))
	require.True(t, jsonpath.ValidBytesWithin([]byte(`[1,[2],[3]]`), 2))
	require.False(t, jsonpath.ValidBytesWithin([]byte(`[1,`), 2))
}
