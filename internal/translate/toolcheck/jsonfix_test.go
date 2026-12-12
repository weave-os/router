package toolcheck

import (
	"strings"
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
		{"cut after nested object open", `{"a":1,"b":{`, `{"a":1}`},
		{"cut after nested array open", `{"a":1,"b":[`, `{"a":1}`},
		{"cut inside first key of nested object", `{"a":1,"b":{"c`, `{"a":1}`},
		{"cut after first key of nested object", `{"a":1,"b":{"c":`, `{"a":1}`},
		{"cut after opening next array element", `{"todos":[{"content":"x","status":"done"},{"content":`, `{"todos":[{"content":"x","status":"done"}]}`},
		{"cut in sibling after closed container", `{"a":1,"b":{"c":2},"d":{"e":`, `{"a":1,"b":{"c":2}}`},
		{"cut two levels into fresh containers", `{"a":[1,2,{"b":[`, `{"a":[1,2]}`},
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

func TestRepairJSON_EveryTruncationOfANestedDocumentKeepsCompleteMembers(t *testing.T) {
	doc := `{"file_path":"/a/b.go","edits":[{"old_string":"x := 1","new_string":"x := 2","lines":[10,11]},{"old_string":"y","new_string":"z","lines":[]}],"meta":{"tags":["a","b"],"owner":{"name":"n","ids":[1,22,333]}},"note":"done"}`
	firstValueEnd := strings.Index(doc, `"/a/b.go"`) + len(`"/a/b.go"`)
	firstEditEnd := strings.Index(doc, "}") + 1
	for cut := 1; cut < len(doc); cut++ {
		got, _ := repairJSON(doc[:cut])
		if cut < firstValueEnd {
			if got != "" {
				assert.Truef(t, gjson.Valid(got), "cut at %d: %s -> %s", cut, doc[:cut], got)
			}
			continue
		}
		if !assert.Truef(t, gjson.Valid(got), "cut at %d: %s -> %q", cut, doc[:cut], got) {
			continue
		}
		assert.Equalf(t, "/a/b.go", gjson.Get(got, "file_path").String(), "cut at %d: %s", cut, got)
		if cut >= firstEditEnd {
			assert.Equalf(t, "x := 1", gjson.Get(got, "edits.0.old_string").String(), "cut at %d: %s", cut, got)
		}
	}
}
