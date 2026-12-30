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
				valid, bracketTooDeep := jsonpath.ValidBytesWithin(document, standardLimit)
				require.Equal(t, json.Valid(document), valid, "%d levels of %s around %s", levels, nesting[0], innermost)
				require.Equal(t, !valid, bracketTooDeep != 0, "%d levels of %s around %s", levels, nesting[0], innermost)
				require.True(t, jsonpath.ValidBytes(document))
			}
		}
	}
	for document, want := range map[string]struct {
		valid          bool
		bracketTooDeep byte
	}{
		`[1,[2],[[3]]]`:     {bracketTooDeep: '['},
		`[1,[2],[{"a":3}]]`: {bracketTooDeep: '{'},
		`[1,[2],[3]]`:       {valid: true},
		`[1,`:               {},
		`{[`:                {},
		`[1,[2] [[3]]]`:     {},
	} {
		valid, bracketTooDeep := jsonpath.ValidBytesWithin([]byte(document), 2)
		require.Equal(t, want.valid, valid, document)
		require.Equal(t, want.bracketTooDeep, bracketTooDeep, document)
	}
}
