package translate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomToolInput_ErrorsAreTyped(t *testing.T) {
	for _, arguments := range []string{`{"input":"a","extra":"b"}`, `{"other":"a"}`, `{"input":1}`, `{"input":null}`} {
		_, err := customToolInput(arguments)
		require.ErrorIs(t, err, ErrCustomToolArguments, arguments)
	}
	for _, want := range []string{"", "null", "patch"} {
		input, err := customToolInput(`{"input":"` + want + `"}`)
		require.NoError(t, err)
		assert.Equal(t, want, input)
	}
}

func TestCustomToolInput_PreservesNonObjectArguments(t *testing.T) {
	for _, test := range []struct {
		arguments string
		want      string
	}{
		{arguments: "not json", want: "not json"},
		{arguments: "  raw input \n", want: "  raw input \n"},
		{arguments: `[1,2]`, want: `[1,2]`},
		{arguments: `true`, want: `true`},
		{arguments: `null`, want: `null`},
		{arguments: `"text(1);"`, want: "text(1);"},
	} {
		input, err := customToolInput(test.arguments)
		require.NoError(t, err)
		assert.Equal(t, test.want, input)
	}
}

func TestCustomToolInput_ErrorNamesKeysNotValues(t *testing.T) {
	for _, test := range []struct {
		arguments string
		want      string
	}{
		{arguments: `{}`, want: "expected exactly one input field, got keys []"},
		{arguments: `{"timeout":5,"code":"secret()"}`, want: "expected exactly one input field, got keys [code timeout]"},
		{arguments: `{"code":"secret()"}`, want: "required string field input is missing, got keys [code]"},
		{arguments: `{"secret token":"x","code":"y"}`, want: "expected exactly one input field, got keys [code <redacted>]"},
	} {
		_, err := customToolInput(test.arguments)
		require.ErrorIs(t, err, ErrCustomToolArguments)
		require.ErrorContains(t, err, test.want)
		assert.NotContains(t, err.Error(), "secret")
	}
}
