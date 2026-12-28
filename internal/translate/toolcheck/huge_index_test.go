package toolcheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The validator reads the last duplicate member and the repair edits the first, so a model can aim a member name at an array as an index.
func TestCheckSurvivesHugeArrayIndexFromDuplicateMembers(t *testing.T) {
	validator := Compile([]byte(`[{"name":"Tool","input_schema":{"type":"object","properties":{"a":{"type":"object","additionalProperties":{"type":"integer"}}}}}]`))
	require.NotNil(t, validator)
	for _, index := range []string{"9223372036854775807", "9223372036854775808", "18446744073709551615"} {
		args := `{"a":[1],"a":{"` + index + `":"5"}}`
		assert.NotPanics(t, func() { assert.Less(t, len(validator.Check("Tool", args).Args), 200) }, args)
	}
}
