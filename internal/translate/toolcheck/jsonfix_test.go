package toolcheck

import (
	"testing"

	"github.com/tidwall/gjson"

	"github.com/stretchr/testify/assert"
)

func TestRepairJSON(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // "" = no repair applied
	}{
		{"truncated mid number", `{"a":1,"b":2`, `{"a":1,"b":2}`},
		{"truncated mid string", `{"a":"hel`, `{"a":"hel"}`},
		{"truncated after backslash", `{"path":"C:\`, `{"path":"C:"}`},
		{"truncated after \\u", `{"a":1,"b":"x\u`, `{"a":1,"b":"x"}`},
		{"truncated after \\u0", `{"a":1,"b":"x\u0`, `{"a":1,"b":"x"}`},
		{"truncated after \\u00", `{"a":1,"b":"x\u00`, `{"a":1,"b":"x"}`},
		{"truncated after \\u00e", `{"a":1,"b":"x\u00e`, `{"a":1,"b":"x"}`},
		{"complete escape at cut", `{"a":"x\n`, `{"a":"x\n"}`},
		{"complete unicode escape at cut", `{"a":"x\u00e9`, `{"a":"x\u00e9"}`},
		{"escaped backslash at cut", `{"a":"C:\\`, `{"a":"C:\\"}`},
		{"literal backslash-u at cut", `{"a":"x\\u00`, `{"a":"x\\u00"}`},
		{"dangling key", `{"a":1,"b":`, `{"a":1}`},
		{"trailing comma", `{"a":1,`, `{"a":1}`},
		{"nested truncation", `{"a":{"b":[1,2`, `{"a":{"b":[1,2]}}`},
		{"markdown fence", "```json\n{\"a\":1}\n```", `{"a":1}`},
		{"bare fence", "```\n{\"a\":1}\n```", `{"a":1}`},
		{"trailing garbage", `{"a":1} and then some prose`, `{"a":1}`},
		{"not json", `read the file please`, ""},
		{"mismatched closer", `{"a":1]`, ""},
		{"valid input untouched", `{"a":1}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, actions := repairJSON(tc.in)
			if tc.want == "" {
				if got != "" {
					// A repair that yields invalid JSON is also a non-repair
					// from the caller's perspective.
					assert.False(t, gjson.Valid(got), "expected no usable repair, got %q", got)
				}
				return
			}
			assert.JSONEq(t, tc.want, got)
			assert.NotEmpty(t, actions)
		})
	}
}
