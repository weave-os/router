package translate

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func requireSameAsFullDecode(t *testing.T, body string) {
	t.Helper()
	full, fullErr := decodeJSONObjectWithNumbers([]byte(body))
	shape, shapeErr := decodeAnthropicCacheShape([]byte(body))
	require.Equal(t, fmt.Sprint(fullErr), fmt.Sprint(shapeErr), body)
	if fullErr != nil {
		return
	}
	requireSameEncoding(t, full, shape, body)
	fullCount, fullErr := validateAnthropicCacheControls(full)
	shapeCount, shapeErr := validateAnthropicCacheControls(shape)
	require.Equal(t, fullErr == nil, shapeErr == nil, body)
	require.Equal(t, fullCount, shapeCount, body)
	for _, place := range []func(map[string]any) (func(), bool){addCacheControlToLastSystemBlock, addCacheControlToLastMessageBlock} {
		fullUndo, fullPlaced := place(full)
		shapeUndo, shapePlaced := place(shape)
		require.Equal(t, fullPlaced, shapePlaced, body)
		requireSameEncoding(t, full, shape, body)
		if fullPlaced {
			fullUndo()
			shapeUndo()
			requireSameEncoding(t, full, shape, body)
		}
	}
}

func requireSameEncoding(t *testing.T, full, shape map[string]any, body string) {
	t.Helper()
	want, err := json.Marshal(full)
	require.NoError(t, err)
	require.Equal(t, string(want), string(marshalCanonicalJSON(shape, 0)), body)
}

func TestCacheShapeMatchesFullDecodeOnEdgeCases(t *testing.T) {
	for name, body := range map[string]string{
		"empty object":            `{}`,
		"null":                    `null`,
		"array":                   `[]`,
		"empty input":             ``,
		"trailing value":          `{"messages":[]} null`,
		"truncated":               `{"messages":[{"role":"user"`,
		"bad escape":              `{"messages":[{"role":"user","content":"\x"}]}`,
		"whitespace":              " {\n \"b\" : [ 1 , 2 ] ,\t\"a\" : { } }\r\n",
		"html and separators":     "{\"system\":[{\"type\":\"text\",\"text\":\"<a href='x'>&\u2028\u2029\u202a\"}]}",
		"escapes":                 `{"messages":[{"role":"user","content":[{"type":"text","text":"\/ \u003c \u0041 \ud83d\ude00 \ud800 \b\f\n\r\t \u0000 \u007f \" \\"}]}]}`,
		"string control escapes":  `{"messages":[{"role":"user","content":"a\bb\fc"}]}`,
		"invalid utf8":            "{\"messages\":[{\"role\":\"user\",\"content\":\"a\xffb\xe2\x80\"}]}",
		"escaped keys":            `{"messages":[{"\u0072ole":"assistant","content":[{"t\u0079pe":"thinking","thinking":"x"},{"type":"text","text":"y"}]}],"\u0061":1}`,
		"duplicate keys":          `{"messages":[{"role":"user"}],"a":1,"messages":[{"role":"user","content":"one","content":"two","x":{"k":1,"k":2,"\u006b":3}}],"a":2}`,
		"numbers":                 `{"a":9007199254740993,"b":1e400,"c":-0,"d":1.50,"e":1E+2,"messages":[{"role":"user","content":[{"type":"tool_use","input":{"id":12345678901234567890}}]}]}`,
		"odd shapes":              `{"system":"text","tools":{"cache_control":1},"messages":[1,null,"x",[],{"content":null},{"content":7},{"role":3,"content":[1,null,[],{"type":4}]}]}`,
		"promote string":          `{"messages":[{"role":"user","content":"a<b>\u0026\/"}]}`,
		"empty content":           `{"system":[],"messages":[{"role":"user","content":[]},{"role":"assistant","content":""}]}`,
		"latest thinking":         `{"messages":[{"role":"user","content":"q"},{"role":"assistant","content":[{"type":"text","text":"a"},{"type":"thinking","thinking":"t","signature":"s"},{"type":"redacted_thinking","data":"d"}]}]}`,
		"one hour after five min": `{"system":[{"type":"text","text":"s"}],"messages":[{"role":"user","content":[{"type":"text","text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`,
		"cache control not map":   `{"system":[{"type":"text","cache_control":null}]}`,
		"cache control bad field": `{"system":[{"type":"text","cache_control":{"type":"ephemeral","nope":{"a":[1]}}}]}`,
		"cache control bad ttl":   `{"tools":[{"name":"a","cache_control":{"type":"ephemeral","ttl":5}}]}`,
		"cache control bad scope": `{"tools":[{"name":"a","cache_control":{"type":"ephemeral","scope":""}}]}`,
		"cache control evict":     `{"tools":[{"name":"a","cache_control":{"evict_on_complete":true,"type":"ephemeral","scope":"global"}}]}`,
	} {
		t.Run(name, func(t *testing.T) { requireSameAsFullDecode(t, body) })
	}
}

func TestCacheShapeKeepsTheNestingLimit(t *testing.T) {
	const outerLevels = 6
	for _, levels := range []int{20, 64, 70, 500, maxDecodedJSONDepth - 1, maxDecodedJSONDepth, maxDecodedJSONDepth + 1, 200_000} {
		for _, nesting := range [][2]string{{"[", "]"}, {`{"b":0,"a":`, "}"}, {`{"a":[1,{"z":2,"y":{}}],"A":`, "}"}} {
			for _, innermost := range []string{"[]", "{}", "[1]"} {
				value := strings.Repeat(nesting[0], levels-outerLevels-1) + innermost + strings.Repeat(nesting[1], levels-outerLevels-1)
				t.Run(fmt.Sprintf("%d levels of %s around %s", levels, nesting[0], innermost), func(t *testing.T) {
					requireSameAsFullDecode(t, `{"messages":[{"role":"assistant","content":[{"type":"tool_use","input":{"value":`+value+`}}]}]}`)
				})
			}
		}
	}
}

func TestCacheRequestWritingDoesNotAllocatePerNestingLevel(t *testing.T) {
	allocated := func(depth int) uint64 {
		text := strings.Repeat("x", 64<<10)
		shape, err := decodeAnthropicCacheShape([]byte(`{"input":` + strings.Repeat(`{"b":0,"a":`, depth) + `"` + text + `"` + strings.Repeat("}", depth) + "}"))
		require.NoError(t, err)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		written := marshalCanonicalJSON(shape, 2*len(text))
		runtime.ReadMemStats(&after)
		require.Contains(t, string(written), text)
		return after.TotalAlloc - before.TotalAlloc
	}
	require.Less(t, allocated(300), 2*allocated(1), "nested objects must not copy what they contain")
}

func TestCanonicalSizeHintCoversEscapedText(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("if (a < b && c > d) { return x; } ", 1000) + `"}]}`)
	shape, err := decodeAnthropicCacheShape(body)
	require.NoError(t, err)
	_, placed := addCacheControlToLastMessageBlock(shape)
	require.True(t, placed)
	hint := canonicalSizeHint(body)
	require.Equal(t, hint, cap(marshalCanonicalJSON(shape, hint)), "escaped text must not make the output buffer grow")
}

func TestCacheShapeMatchesFullDecodeOnGeneratedRequests(t *testing.T) {
	choices := &seededChoices{state: 20261229}
	for range 20_000 {
		requireSameAsFullDecode(t, generatedRequest(choices))
	}
}

func FuzzCacheShapeMatchesFullDecode(f *testing.F) {
	choices := &seededChoices{state: 1}
	for range 50 {
		f.Add(generatedRequest(choices))
	}
	f.Fuzz(func(t *testing.T, body string) {
		requireSameAsFullDecode(t, body)
	})
}

type seededChoices struct{ state uint64 }

func (c *seededChoices) below(n int) int {
	c.state += 0x9e3779b97f4a7c15
	z := c.state
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return int((z ^ z>>31) % uint64(n))
}

func generatedRequest(choices *seededChoices) string {
	pick := func(options ...string) string { return options[choices.below(len(options))] }
	space := func() string { return pick("", "", "", " ", "\n\t") }
	list := func(limit int, element func() string) string {
		elements := make([]string, choices.below(limit+1))
		for i := range elements {
			elements[i] = space() + element() + space()
		}
		return "[" + strings.Join(elements, ",") + "]"
	}
	object := func(members ...string) string {
		for i := len(members) - 1; i > 0; i-- {
			j := choices.below(i + 1)
			members[i], members[j] = members[j], members[i]
		}
		kept := members[:0]
		for _, member := range members {
			if choices.below(6) > 0 {
				kept = append(kept, space()+member)
			}
		}
		return "{" + strings.Join(kept, ","+space()) + "}"
	}
	text := func() string {
		var out strings.Builder
		for range choices.below(6) {
			out.WriteString(pick("plain words", "<&>", `\"`, `\\`, `\n`, `\/`, `\u003c`, `\u00e9`, `\ud83d\ude00`, `\ud800`, "\u2028", "é", "😀", "\xff", "\u202a", strings.Repeat("long ", 60)))
		}
		return `"` + out.String() + `"`
	}
	var value func(depth int) string
	value = func(depth int) string {
		if depth == 0 || choices.below(3) == 0 {
			return pick(text(), "1", "-0", "1.0", "9007199254740993", "1E+2", "true", "false", "null", "{}", "[]")
		}
		if choices.below(2) == 0 {
			return list(3, func() string { return value(depth - 1) })
		}
		return object(`"b":`+value(depth-1), `"a":`+value(depth-1), `"\u0061":`+value(depth-1), `"é<":`+value(depth-1), text()+":"+value(depth-1))
	}
	policy := func() string {
		return pick(`{"type":"ephemeral"}`, `{"type":"ephemeral"}`, `{"ttl":"1h","type":"ephemeral"}`, `{"type":"ephemeral","ttl":"5m"}`, `{"type":"ephemeral","scope":"global"}`, `{"evict_on_complete":true,"type":"ephemeral"}`, value(1))
	}
	block := func() string {
		members := []string{`"type":` + pick(`"text"`, `"tool_use"`, `"tool_result"`, `"thinking"`, `"redacted_thinking"`, value(0)), `"text":` + text(), `"input":` + value(3)}
		if choices.below(4) == 0 {
			members = append(members, `"cache_control":`+policy())
		}
		return pick(object(members...), object(members...), object(members...), value(1))
	}
	message := func() string {
		return pick(object(`"role":`+pick(`"user"`, `"assistant"`, `"system"`, value(0)), `"content":`+pick(text(), list(4, block), list(4, block), value(1))), value(1))
	}
	return space() + object(`"model":`+text(), `"tools":`+pick(list(3, block), value(1)), `"system":`+pick(text(), list(3, block), value(1)), `"messages":`+pick(list(5, message), list(5, message), value(1)), `"metadata":`+value(2), `"max_tokens":32000`) + space()
}
