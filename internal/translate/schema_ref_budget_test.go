package translate

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// sharedRefSchemaBody builds a request whose tool input_schema shares one
// definition at every level. A $ref inliner that copies the target each time
// it is referenced turns these 1.5 KB into roughly 6.5 MB at 16 levels, and
// keeps quadrupling for every two levels after that.
func sharedRefSchemaBody(levels int) []byte {
	var b strings.Builder
	b.WriteString(`{"model":"m","max_tokens":16,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"do","input_schema":{"$defs":{`)
	b.WriteString(`"L0":{"type":"object","properties":{"leaf":{"type":"string"}}}`)
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&b, `,"L%d":{"type":"object","properties":{"a":{"$ref":"#/$defs/L%d"},"b":{"$ref":"#/$defs/L%d"}}}`, i, i-1, i-1)
	}
	b.WriteString(`},"$ref":"#/$defs/L` + strconv.Itoa(levels) + `"}}]}`)
	return []byte(b.String())
}

// The emitted request must stay within a small multiple of the input. The
// exact ceiling matters less than the property: expansion stops at a budget
// instead of growing with the number of $refs.
const schemaRefOutputCeiling = 1 << 20

func TestPrepareOpenAI_SharedSchemaRefsStayWithinBudget(t *testing.T) {
	body := sharedRefSchemaBody(16)
	require.Less(t, len(body), 2048, "the request itself is small")

	env, err := ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(nil, EmitOptions{TargetModel: "deepseek/deepseek-v4-pro"})
	require.NoError(t, err)
	require.LessOrEqual(t, len(prep.Body), schemaRefOutputCeiling,
		"a small tool schema must not expand without bound")

	params := gjson.GetBytes(prep.Body, "tools.0.function.parameters")
	require.True(t, params.Exists())

	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(params.Raw), &out))
	// The over-budget schema is handed on unresolved, not stripped: the $ref
	// and the $defs it points at are both still there.
	require.Contains(t, out, "$ref", "the over-budget schema must survive unresolved")
	defs, ok := out["$defs"].(map[string]any)
	require.True(t, ok, "an unresolved $ref must keep the $defs it points at")
	assert.NotEmpty(t, defs)
}

func TestPrepareGemini_UnresolvedRefWithoutDefinitionsStillDegrades(t *testing.T) {
	body := []byte(`{"model":"m","max_tokens":16,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"do","input_schema":{"type":"object","properties":{"x":{"$ref":"#/$defs/Missing"}}}}]}`)
	env, err := ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(nil, EmitOptions{TargetModel: "gemini-3-pro"})
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(prep.Body, `tools.0.functionDeclarations.0.parameters`).Exists(),
		"a $ref with no definitions must keep degrading, not reach Gemini as an under-constrained schema")
}

func TestPrepareGemini_SharedSchemaRefsStopAtTheBudget(t *testing.T) {
	env, err := ParseAnthropic(sharedRefSchemaBody(16))
	require.NoError(t, err)

	prep, err := env.PrepareGemini(nil, EmitOptions{TargetModel: "gemini-3-pro"})
	require.NoError(t, err, "an unrepresentable schema degrades instead of failing the turn")
	require.LessOrEqual(t, len(prep.Body), schemaRefOutputCeiling,
		"a small tool schema must not expand without bound")

	// Gemini cannot represent the schema, so the tool is declared without
	// parameters rather than sent 6.5 MB wide.
	tools := gjson.GetBytes(prep.Body, `tools.0.functionDeclarations`)
	require.True(t, tools.Exists(), "the tool declaration is still emitted")
	assert.False(t, gjson.GetBytes(prep.Body, `tools.0.functionDeclarations.0.parameters`).Exists(),
		"the over-budget schema is not sent to Gemini")
}
