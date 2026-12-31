package translate

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/jsonpath"

	"github.com/stretchr/testify/require"
)

func TestJSONWriter_SimpleObject(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("a")
	w.Str("b")
	w.Key("c")
	w.Int(1)
	w.EndObj()
	require.JSONEq(t, `{"a":"b","c":1}`, string(w.Bytes()))
}

func TestJSONWriter_NestedObject(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("outer")
	w.Obj()
	w.Key("inner")
	w.Bool(true)
	w.EndObj()
	w.EndObj()
	require.JSONEq(t, `{"outer":{"inner":true}}`, string(w.Bytes()))
}

func TestJSONWriter_Array(t *testing.T) {
	w := newJSONWriter()
	w.Arr()
	w.Int(1)
	w.Int(2)
	w.Int(3)
	w.EndArr()
	require.JSONEq(t, `[1,2,3]`, string(w.Bytes()))
}

func TestJSONWriter_ArrayOfObjects(t *testing.T) {
	w := newJSONWriter()
	w.Arr()
	w.Obj()
	w.Key("x")
	w.Int(1)
	w.EndObj()
	w.Obj()
	w.Key("x")
	w.Int(2)
	w.EndObj()
	w.EndArr()
	require.JSONEq(t, `[{"x":1},{"x":2}]`, string(w.Bytes()))
}

func TestJSONWriter_Raw(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("data")
	w.Raw(`{"nested":"value"}`)
	w.EndObj()
	require.JSONEq(t, `{"data":{"nested":"value"}}`, string(w.Bytes()))
}

func TestJSONWriter_Null(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("key")
	w.Null()
	w.EndObj()
	require.JSONEq(t, `{"key":null}`, string(w.Bytes()))
}

func TestJSONWriter_EmptyContainers(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("arr")
	w.Arr()
	w.EndArr()
	w.Key("obj")
	w.Obj()
	w.EndObj()
	w.EndObj()
	require.JSONEq(t, `{"arr":[],"obj":{}}`, string(w.Bytes()))
}

func TestJSONWriter_DeepNesting_NoPanic(t *testing.T) {
	w := newJSONWriter()
	depth := 70
	for i := 0; i < depth; i++ {
		w.Obj()
		w.Key("n")
	}
	w.Str("leaf")
	for i := 0; i < depth; i++ {
		w.EndObj()
	}
	got := w.Bytes()
	require.NotEmpty(t, got, "should produce output without panic")
}

func TestJSONWriter_StringEscaping(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("q")
	w.Str(`say "hello"`)
	w.Key("bs")
	w.Str(`back\slash`)
	w.Key("nl")
	w.Str("line1\nline2")
	w.EndObj()

	got := string(w.Bytes())
	require.JSONEq(t, `{"q":"say \"hello\"","bs":"back\\slash","nl":"line1\nline2"}`, got)
}

func TestJSONWriter_DeepNestingExactSeparators(t *testing.T) {
	w := newJSONWriter()
	const depth = 70
	var want strings.Builder
	for i := 0; i < depth; i++ {
		w.Obj()
		w.Key("a")
		w.Int(int64(i))
		w.Key("next")
		want.WriteString(`{"a":`)
		want.WriteString(strconv.Itoa(i))
		want.WriteString(`,"next":`)
	}
	w.Arr()
	w.Int(1)
	w.Int(2)
	w.EndArr()
	want.WriteString(`[1,2]`)
	for i := 0; i < depth; i++ {
		w.EndObj()
		want.WriteByte('}')
	}
	got := w.Bytes()
	require.True(t, json.Valid(got))
	require.Equal(t, want.String(), string(got))
}

func TestJSONWriterCap_Bounded(t *testing.T) {
	w := newJSONWriterCap(64 << 20)
	require.Equal(t, maxJSONWriterInitialCap, cap(w.buf))

	arrContent := jsonpath.Get(`[{"type":"unsupported","data":"`+strings.Repeat("x", 4096)+`"}]`, "@this")
	require.Equal(t, defaultJSONWriterCap, toolResultBlockInitialCap("toolu_1", arrContent))
}

func TestJSONWriter_SmallObjectLowAllocs(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		w := newJSONWriter()
		w.Obj()
		w.Key("role")
		w.Str("tool")
		w.Key("content")
		w.Str("ok")
		w.EndObj()
		_ = w.Bytes()
	})
	require.LessOrEqual(t, allocs, 2.0)
}
