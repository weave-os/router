package translate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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

func TestNewJSONWriterWithCap_EmptyWriterReturnsNoBytes(t *testing.T) {
	w := newJSONWriter()
	require.Nil(t, w.Bytes(), "an empty writer must return nil like bytes.Buffer.Bytes")
}

func TestNewJSONWriterWithCap_PositiveHintPresizesBuffer(t *testing.T) {
	w := newJSONWriterWithCap(256)
	require.Nil(t, w.Bytes())

	w.Obj()
	w.Key("model")
	w.Str("gpt")
	w.EndObj()

	require.Equal(t, `{"model":"gpt"}`, string(w.Bytes()))
	assert.GreaterOrEqual(t, cap(w.buf), 256)
}

func TestNewJSONWriterWithCap_ZeroHintBehavesLikeDefault(t *testing.T) {
	w := newJSONWriterWithCap(0)
	require.Nil(t, w.Bytes())

	w.Arr()
	w.Int(7)
	w.EndArr()

	require.Equal(t, `[7]`, string(w.Bytes()))
}

func TestNewJSONWriterWithCap_NegativeHintIsIgnored(t *testing.T) {
	w := newJSONWriterWithCap(-16)
	require.Nil(t, w.Bytes())

	w.Obj()
	w.Key("k")
	w.Bool(false)
	w.EndObj()

	require.Equal(t, `{"k":false}`, string(w.Bytes()))
}

func TestJSONWriter_SpillsPastInlineBuffer(t *testing.T) {
	w := newJSONWriter()
	payload := strings.Repeat("abcdefgh", 32)
	w.Obj()
	w.Key("prefix")
	w.Str("keep")
	w.Key("body")
	w.Str(payload)
	w.EndObj()

	want := `{"prefix":"keep","body":"` + payload + `"}`
	require.Equal(t, want, string(w.Bytes()))
	assert.Greater(t, cap(w.buf), len(w.inlineBuf))
}

func TestJSONWriter_Float(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("half")
	w.Float(1.5)
	w.Key("whole")
	w.Float(3)
	w.Key("negative")
	w.Float(-0.25)
	w.EndObj()

	require.Equal(t, `{"half":1.5,"whole":3,"negative":-0.25}`, string(w.Bytes()))
}

func TestJSONWriter_RawBytes(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("data")
	w.RawBytes([]byte("[1,2,3]"))
	w.Key("empty")
	w.RawBytes(nil)
	w.EndObj()

	require.Equal(t, `{"data":[1,2,3],"empty":}`, string(w.Bytes()))
}

func nestedArrays(depth int) []byte {
	w := newJSONWriter()
	for i := 0; i < depth; i++ {
		w.Arr()
	}
	w.Int(0)
	for i := 0; i < depth; i++ {
		w.EndArr()
	}
	return w.Bytes()
}

func TestJSONWriter_NestingAcrossInlineBoundary(t *testing.T) {
	for _, depth := range []int{15, 16, 17, 70} {
		want := strings.Repeat("[", depth) + "0" + strings.Repeat("]", depth)
		assert.Equal(t, want, string(nestedArrays(depth)), "depth %d", depth)
	}
}

func TestJSONWriter_ExactBytesOnEscapedContent(t *testing.T) {
	w := newJSONWriter()
	w.Obj()
	w.Key("line\u2028sep")
	w.Str("tab\there")
	w.Key("quote\"key")
	w.Str("back\\slash")
	w.Key("control")
	w.Str("\x01\x1f")
	w.Key("invalid")
	w.Str("\xff")
	w.Key("truncated")
	w.Str("\xe4\xb8")
	w.EndObj()

	want := "{" +
		"\"line\\u2028sep\":\"tab\\u0009here\"," +
		"\"quote\\\"key\":\"back\\\\slash\"," +
		"\"control\":\"\\u0001\\u001f\"," +
		"\"invalid\":\"\ufffd\"," +
		"\"truncated\":\"\ufffd\ufffd\"" +
		"}"
	assert.Equal(t, want, string(w.Bytes()))
}

func TestNewJSONWriterWithCap_CapsLargeHint(t *testing.T) {
	w := newJSONWriterWithCap(32 << 20)
	require.Nil(t, w.Bytes())

	w.Obj()
	w.Key("k")
	w.Str("v")
	w.EndObj()

	require.Equal(t, `{"k":"v"}`, string(w.Bytes()))
	assert.Equal(t, maxInitialJSONCapacity, cap(w.buf))
}

func TestBuildAnthropicFromOpenAI_CapsBufferWhenToolsDropped(t *testing.T) {
	bigDesc := strings.Repeat("x", 256<<10)
	raw := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}],"tool_choice":"none","tools":[{"type":"function","function":{"name":"lookup","description":"` + bigDesc + `","parameters":{"type":"object"}}}]}`)
	require.Greater(t, len(raw), 256<<10)

	env, err := ParseOpenAI(raw)
	require.NoError(t, err)

	out := env.buildAnthropicFromOpenAI(EmitOptions{TargetModel: "claude-sonnet-4-5"})
	require.True(t, json.Valid(out))
	assert.NotContains(t, string(out), `"tools"`)
	assert.Less(t, len(out), 4<<10)
	assert.LessOrEqual(t, cap(out), maxInitialJSONCapacity)
}

func TestPrepareGemini_AnthropicWriterSizedAfterToolFiltering(t *testing.T) {
	bigDomain := strings.Repeat("a", 128<<10)
	raw := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search_20250305","name":"web_search","allowed_domains":["` + bigDomain + `"]}]}`)
	require.Greater(t, len(raw), 128<<10)

	env, err := ParseAnthropic(raw)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(nil, EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)
	require.True(t, json.Valid(prep.Body))
	assert.Equal(t, 1, prep.Stats.ServerToolsStripped)
	assert.Less(t, len(prep.Body), 1<<10)
	assert.Less(t, cap(prep.Body), 4<<10)
}
