package toolcheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRepairsKeepMemberNames(t *testing.T) {
	const stringMap = `[{"name":"t","input_schema":{"type":"object","additionalProperties":{"type":"string"}}}]`
	const emptyNames = `[{"name":"t","input_schema":{"type":"object","properties":{"":{"type":"object","properties":{"":{"type":"object","properties":{"n":{"type":"integer"}}}}}}}}]`
	const closedUnion = `[{"name":"t","input_schema":{"type":"object","anyOf":[{"type":"object","properties":{"a":{}},"additionalProperties":false},{"type":"object","properties":{"a":{},"b":{}},"additionalProperties":false}]}}]`
	for _, tc := range []struct{ name, tools, args, want string }{
		{"colon", stringMap, `{":x":5}`, `{":x":"5"}`},
		{"colon beside the same word", stringMap, `{"x":"keep",":x":""}`, `{"x":"keep"}`},
		{"brackets", stringMap, `{"[x]":5,"a":"b"}`, `{"[x]":"5","a":"b"}`},
		{"exclamation mark", stringMap, `{"!x":5,"a":"b"}`, `{"!x":"5","a":"b"}`},
		{"brace", stringMap, `{"{x":5,"a":"b"}`, `{"{x":"5","a":"b"}`},
		{"pipe", stringMap, `{"a|b":5,"a":"b"}`, `{"a|b":"5","a":"b"}`},
		{"quote", stringMap, `{"a":"b","\"x":null}`, `{"a":"b"}`},
		{"quote beside another repair", stringMap, `{"a":"b","\"x":null,"n":5}`, `{"a":"b","n":"5"}`},
		{"extra names reported by two branches", closedUnion, `{"x|y":5,"a":1,"[z":6}`, `{"a":1}`},
		{"empty names", emptyNames, `{"":{"":{"n":"5"}}}`, `{"":{"":{"n":5}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.JSONEq(t, tc.want, Compile([]byte(tc.tools)).Check("t", tc.args).Args)
		})
	}
}

func TestDeletingAMissingNameChangesNothing(t *testing.T) {
	for _, name := range []string{"a|b", "[x", "{x", "!x", `"x`} {
		t.Run(name, func(t *testing.T) {
			document := newArgumentDocument(`{"a":"b"}`)
			changed, ok := document.delete([]string{name})
			assert.False(t, changed)
			assert.True(t, ok)
			assert.False(t, document.firstEditApplied, "the document is not parsed again")
			assert.Equal(t, `{"a":"b"}`, document.materialize())
		})
	}
}

func TestEmptyNameIsEditedInPlace(t *testing.T) {
	document := newArgumentDocument(`{"x":{"b":1,"":5},"y":{"":6}}`)
	path := document.editPath([]string{"x", ""})
	sibling := document.nodeAt([]string{"y"})
	assert.True(t, document.replace(path, `"5"`))
	assert.Same(t, sibling, document.nodeAt([]string{"y"}), "the other arguments are not parsed again")
	assert.Equal(t, `{"x":{"b":1,"":"5"},"y":{"":6}}`, document.materialize())
}

func TestUnusualNamesAreEditedInPlace(t *testing.T) {
	for _, name := range []string{"a|b", "[x", "{x", "!x", `"x`} {
		t.Run(name, func(t *testing.T) {
			args := "{" + quoteArgumentString(name) + `:5,"a":"b"}`
			document := newArgumentDocument(args)
			path := document.editPath([]string{name})
			assert.True(t, document.replace(path, `"5"`))
			assert.Equal(t, args, document.original, "the document is not parsed again")
			assert.JSONEq(t, "{"+quoteArgumentString(name)+`:"5","a":"b"}`, document.materialize())
		})
	}
}
