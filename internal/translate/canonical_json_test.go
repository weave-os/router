package translate

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The canonical form feeds a persisted hash, so its bytes must never change.
func TestCanonicalizeJSONForm(t *testing.T) {
	for name, tc := range map[string]struct{ raw, want string }{
		"sorts keys at every depth":        {`{"b":{"d":1,"c":2},"a":[{"z":0,"y":0}]}`, `{"a":[{"y":0,"z":0}],"b":{"c":2,"d":1}}`},
		"keeps the last duplicate":         {`{"a":1,"b":2,"\u0061":{"c":3}}`, `{"a":{"c":3},"b":2}`},
		"drops whitespace":                 {" { \"a\" : [ 1 , 2 ] ,\n\t\"b\" : { } } ", `{"a":[1,2],"b":{}}`},
		"keeps number spelling":            {`[1.0,1e3,-0,12345678901234567890]`, `[1.0,1e3,-0,12345678901234567890]`},
		"escapes HTML inside containers":   {`{"<k>":"a<b>&c"}`, `{"\u003ck\u003e":"a\u003cb\u003e\u0026c"}`},
		"keeps value escapes as written":   {`{"a":"\u00e9\/é\n"}`, `{"a":"\u00e9\/é\n"}`},
		"decodes and re-encodes keys":      {`{"\u00e9\/":1}`, `{"é/":1}`},
		"replaces invalid UTF-8 in keys":   {"{\"\xff\":1}", "{\"\ufffd\":1}"},
		"escapes line separators":          {"[\"\u2028\"]", `["\u2028"]`},
		"leaves a top-level scalar as is":  {` "<" `, `"<"`},
		"keeps null":                       {`{"b":null,"a":[null]}`, `{"a":[null],"b":null}`},
		"handles empty containers":         {`[{},[],{"a":[]}]`, `[{},[],{"a":[]}]`},
		"ignores structure inside strings": {`{"a":"}],{\"b\":1","A":"\\"}`, `{"A":"\\","a":"}],{\"b\":1"}`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := canonicalizeJSON(json.RawMessage(tc.raw))
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
	for _, raw := range []string{"", " ", `{"a":}`, `{"a":1`, `[1,]`, `{} {}`} {
		_, err := canonicalizeJSON(json.RawMessage(raw))
		assert.Error(t, err, raw)
	}
}

// Each nesting level used to parse and re-encode everything below it.
func TestCanonicalizeJSONWorkDoesNotGrowWithDepth(t *testing.T) {
	leaf := `{"type":"string","description":"` + strings.Repeat("x", 64<<10) + `"}`
	allocated := func(depth int) uint64 {
		raw := json.RawMessage(strings.Repeat(`{"properties":{"p":`, depth) + leaf + strings.Repeat(`},"type":"object"}`, depth))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := canonicalizeJSON(raw)
		runtime.ReadMemStats(&after)
		require.NoError(t, err)
		return after.TotalAlloc - before.TotalAlloc
	}
	shallow, deep := allocated(1), allocated(40)
	assert.Less(t, deep, 2*shallow, "the schema text must be copied a fixed number of times")
}
