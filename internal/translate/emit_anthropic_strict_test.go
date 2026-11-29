package translate

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnthropicStrictShouldAnalyze(t *testing.T) {
	assert.False(t, anthropicStrictShouldAnalyze(false, true), "strict false must skip the walk")
	assert.False(t, anthropicStrictShouldAnalyze(true, false), "missing CapStrictTools must skip the walk")
	assert.False(t, anthropicStrictShouldAnalyze(false, false))
	assert.True(t, anthropicStrictShouldAnalyze(true, true))
}

func TestAnthropicStrictDecodePointerSegment(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"plain", "plain", true},
		{"a~1b", "a/b", true},
		{"a~0b", "a~b", true},
		{"a~0~1b", "a~/b", true},
		{"~01", "~1", true},
		{"foo~", "", false},
		{"foo~2", "", false},
		{"~", "", false},
	}
	for _, tc := range cases {
		got, ok := anthropicStrictDecodePointerSegment(tc.in)
		assert.Equal(t, tc.ok, ok, "in=%q", tc.in)
		if tc.ok {
			assert.Equal(t, tc.want, got, "in=%q", tc.in)
		}
	}
}

func TestAnthropicStrictResolveLocalRef_PointerEscapes(t *testing.T) {
	root := map[string]any{
		"$defs": map[string]any{
			"a/b": map[string]any{"type": "string"},
			"a~b": map[string]any{"type": "integer"},
		},
	}
	got, ok := anthropicStrictResolveLocalRef(root, "#/$defs/a~1b")
	require.True(t, ok)
	assert.Equal(t, "string", got.(map[string]any)["type"])

	got, ok = anthropicStrictResolveLocalRef(root, "#/$defs/a~0b")
	require.True(t, ok)
	assert.Equal(t, "integer", got.(map[string]any)["type"])

	_, ok = anthropicStrictResolveLocalRef(root, "#/$defs/a~1b/extra")
	assert.False(t, ok, "extra path segments must fail closed")

	_, ok = anthropicStrictResolveLocalRef(root, "#/$defs/foo~")
	assert.False(t, ok, "malformed escape must fail closed")

	_, ok = anthropicStrictResolveLocalRef(root, "#/components/schemas/X")
	assert.False(t, ok, "non-local refs must fail closed")
}

func TestAnthropicStrictSchemaCompatible_EscapedDefName(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"item": map[string]any{"$ref": "#/$defs/a~1b"},
		},
		"required": []any{"item"},
		"$defs": map[string]any{
			"a/b": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           map[string]any{"n": map[string]any{"type": "string"}},
				"required":             []any{"n"},
			},
		},
	}
	ok, visits := anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, anthropicStrictMaxDepth)
	assert.True(t, ok, "escaped local $ref must resolve and validate")
	assert.Greater(t, visits, 0)
}

func TestAnthropicStrictSchemaCompatible_DiamondRefsBounded(t *testing.T) {
	const n = 24
	defs := map[string]any{}
	for i := 0; i < n-1; i++ {
		child := map[string]any{"$ref": fmt.Sprintf("#/$defs/D%d", i+1)}
		defs[fmt.Sprintf("D%d", i)] = map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           map[string]any{"a": child, "b": child},
			"required":             []any{"a", "b"},
		}
	}
	defs[fmt.Sprintf("D%d", n-1)] = map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           map[string]any{"leaf": map[string]any{"type": "string"}},
		"required":             []any{"leaf"},
	}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           map[string]any{"x": map[string]any{"$ref": "#/$defs/D0"}},
		"required":             []any{"x"},
		"$defs":                defs,
	}
	ok, visits := anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, anthropicStrictMaxDepth)
	require.True(t, ok)
	// Without memoization this is Θ(2^n). With memo + budgets, work stays near-linear.
	assert.Less(t, visits, 500, "diamond $refs must not re-traverse exponentially (visits=%d)", visits)
}

func TestAnthropicStrictSchemaCompatible_VisitBudgetExceeded(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"a": map[string]any{"type": "string"},
			"b": map[string]any{"type": "string"},
			"c": map[string]any{"type": "string"},
		},
		"required": []any{"a", "b", "c"},
	}
	ok, visits := anthropicStrictSchemaCompatibleCounted(schema, 3, anthropicStrictMaxDepth)
	assert.False(t, ok, "exceeding visit budget must fail closed")
	assert.Greater(t, visits, 3)
}

func TestAnthropicStrictSchemaCompatible_DepthExceeded(t *testing.T) {
	// Nest properties deeper than the allowed depth.
	inner := map[string]any{"type": "string"}
	for i := 0; i < 8; i++ {
		inner = map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           map[string]any{"n": inner},
			"required":             []any{"n"},
		}
	}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           map[string]any{"root": inner},
		"required":             []any{"root"},
	}
	ok, _ := anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, 4)
	assert.False(t, ok, "exceeding nesting depth must fail closed")
}

func TestAnthropicStrictSchemaCompatible_MemoizedRefRespectsDeeperDepth(t *testing.T) {
	// Visit #$defs/L shallowly first (ordered array items), memoize success with
	// relDepth 0, then reuse the same ref under a deeper nest that exceeds maxDepth.
	deep := map[string]any{"$ref": "#/$defs/L"}
	for i := 0; i < 4; i++ {
		deep = map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           map[string]any{"n": deep},
			"required":             []any{"n"},
		}
	}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"seq": map[string]any{
				"type": "array",
				"items": []any{
					map[string]any{"$ref": "#/$defs/L"},
					deep,
				},
			},
		},
		"required": []any{"seq"},
		"$defs": map[string]any{
			"L": map[string]any{"type": "string"},
		},
	}
	// maxDepth=7 reaches the deep $ref node so the memoized depth check runs;
	// maxDepth=6 would reject that node earlier via depth > maxDepth alone.
	ok, _ := anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, 7)
	assert.False(t, ok, "memoized shallow $ref must still fail when reused past max depth")

	ok, _ = anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, anthropicStrictMaxDepth)
	assert.True(t, ok, "same schema must pass with a sufficient depth budget")
}

func TestAnthropicStrictSchemaCompatible_NullSubschemaInRefTarget(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"item": map[string]any{"$ref": "#/$defs/L"},
		},
		"required": []any{"item"},
		"$defs": map[string]any{
			"L": map[string]any{
				"type":  "array",
				"items": nil,
			},
		},
	}
	ok, _ := anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, anthropicStrictMaxDepth)
	assert.False(t, ok, "null schema under a referenced definition must be incompatible")
}

func TestAnthropicStrictSchemaCompatible_DynamicRefsRejected(t *testing.T) {
	cases := []struct {
		keyword string
		value   any
	}{
		{"$recursiveRef", "#"},
		{"$recursiveAnchor", true},
		{"$dynamicRef", "#"},
		{"$dynamicAnchor", "node"},
	}
	for _, tc := range cases {
		t.Run(tc.keyword, func(t *testing.T) {
			schema := map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"child": map[string]any{tc.keyword: tc.value},
				},
				"required": []any{"child"},
			}
			ok, _ := anthropicStrictSchemaCompatibleCounted(schema, anthropicStrictMaxVisits, anthropicStrictMaxDepth)
			assert.False(t, ok, "%s must omit strict compatibility", tc.keyword)
		})
	}
}
