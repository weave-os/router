package toolcheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Before repair matched member names exactly, these duplicate members made it use a name as an array index and pad the array up to it.
func TestCheckSurvivesHugeArrayIndexFromDuplicateMembers(t *testing.T) {
	validator := Compile([]byte(`[{"name":"Tool","input_schema":{"type":"object","properties":{"a":{"type":"object","additionalProperties":{"type":"integer"}}}}}]`))
	require.NotNil(t, validator)
	for _, index := range []string{"9223372036854775807", "9223372036854775808", "18446744073709551615"} {
		args := `{"a":[1],"a":{"` + index + `":"5"}}`
		assert.NotPanics(t, func() { assert.Less(t, len(validator.Check("Tool", args).Args), 200) }, args)
	}
}
