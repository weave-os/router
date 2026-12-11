package translate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartsWithJSONObject(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"compact object", `{"a":1}`, true},
		{"leading spaces", `   {"a":1}`, true},
		{"leading tab", "\t\t{}", true},
		{"leading newlines", "\n\r\n{ }", true},
		{"array", `[1,2,3]`, false},
		{"string", `"hello"`, false},
		{"number", `42`, false},
		{"bracketed array with spaces", `  [1]`, false},
		{"object with inner whitespace", `{  "a" : 1 }`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, startsWithJSONObject([]byte(tc.body)))
			assert.Equal(t, tc.want, validateJSONObject([]byte(tc.body)) == nil)
		})
	}
}

func TestValidateJSONObjectErrors(t *testing.T) {
	require.ErrorIs(t, validateJSONObject([]byte(`{"a":`)), ErrNotJSONObject)
	require.ErrorIs(t, validateJSONObject([]byte(`not json`)), ErrNotJSONObject)
	require.ErrorIs(t, validateJSONObject([]byte(`[1,2]`)), ErrNotJSONObject)
	require.ErrorIs(t, validateJSONObject(nil), ErrNotJSONObject)
	require.NoError(t, validateJSONObject([]byte(`{"a":1}`)))
	require.NoError(t, validateJSONObject([]byte("  \n{}")))
}
