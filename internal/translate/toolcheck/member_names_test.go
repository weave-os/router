package toolcheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRepairsKeepMemberNames(t *testing.T) {
	const stringMap = `[{"name":"t","input_schema":{"type":"object","additionalProperties":{"type":"string"}}}]`
	const emptyNames = `[{"name":"t","input_schema":{"type":"object","properties":{"":{"type":"object","properties":{"":{"type":"object","properties":{"n":{"type":"integer"}}}}}}}}]`
	for _, tc := range []struct{ name, tools, args, want string }{
		{"colon", stringMap, `{":x":5}`, `{":x":"5"}`},
		{"colon beside the same word", stringMap, `{"x":"keep",":x":""}`, `{"x":"keep"}`},
		{"brackets", stringMap, `{"[x]":5,"a":"b"}`, `{"[x]":"5","a":"b"}`},
		{"empty names", emptyNames, `{"":{"":{"n":"5"}}}`, `{"":{"":{"n":5}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.JSONEq(t, tc.want, Compile([]byte(tc.tools)).Check("t", tc.args).Args)
		})
	}
}
