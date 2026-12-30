package translate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nestedJSONObject(depth int) []byte {
	var b strings.Builder
	b.WriteString(`{"a":`)
	for i := 1; i < depth; i++ {
		b.WriteByte('[')
	}
	b.WriteByte('1')
	for i := 1; i < depth; i++ {
		b.WriteByte(']')
	}
	b.WriteByte('}')
	return []byte(b.String())
}

func TestValidateJSONObjectRejectsDeepNesting(t *testing.T) {
	require.NoError(t, ValidateJSONObject(nestedJSONObject(MaxJSONNestingDepth)),
		"depth %d must be accepted", MaxJSONNestingDepth)

	err := ValidateJSONObject(nestedJSONObject(MaxJSONNestingDepth + 1))
	require.ErrorIs(t, err, ErrNotJSONObject, "depth %d must be rejected", MaxJSONNestingDepth+1)

	inString := []byte(`{"model":"m","text":"` + strings.Repeat("[", MaxJSONNestingDepth+50) + `\"` + strings.Repeat("{", MaxJSONNestingDepth+50) + `\\` + `"}`)
	require.NoError(t, ValidateJSONObject(inString), "brackets inside JSON strings must not count toward nesting depth")

	huge := nestedJSONObject(100_000)
	start := time.Now()
	err = ValidateJSONObject(huge)
	require.ErrorIs(t, err, ErrNotJSONObject)
	assert.Less(t, time.Since(start), time.Second, "deeply nested body must be rejected iteratively and quickly")
}

func TestParseEndpointsRejectDeepNesting(t *testing.T) {
	deep := nestedJSONObject(MaxJSONNestingDepth + 1)

	_, err := ParseOpenAI(deep)
	require.ErrorIs(t, err, ErrNotJSONObject)

	_, err = ParseAnthropic(deep)
	require.ErrorIs(t, err, ErrNotJSONObject)

	_, err = ParseGemini(deep)
	require.ErrorIs(t, err, ErrNotJSONObject)

	_, err = ConvertResponsesToChatCompletions(deep)
	require.ErrorIs(t, err, ErrNotJSONObject)
}

func TestValidateJSONObjectRejectsDuplicateTopLevelKeys(t *testing.T) {
	duplicates := map[string][]byte{
		"plain duplicate model":           []byte(`{"model":"claude-haiku-4-5","model":"claude-opus-4-6","messages":[]}`),
		"unicode escaped duplicate model": []byte(`{"model":"claude-haiku-4-5","\u006dodel":"claude-opus-4-6","messages":[]}`),
		"duplicate non-model key":         []byte(`{"model":"m","stream":false,"stream":true}`),
	}
	for name, body := range duplicates {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, ValidateJSONObject(body), ErrNotJSONObject)

			_, err := ParseOpenAI(body)
			require.ErrorIs(t, err, ErrNotJSONObject)

			_, err = ParseAnthropic(body)
			require.ErrorIs(t, err, ErrNotJSONObject)

			_, err = ParseGemini(body)
			require.ErrorIs(t, err, ErrNotJSONObject)

			_, err = ConvertResponsesToChatCompletions(body)
			require.ErrorIs(t, err, ErrNotJSONObject)
		})
	}

	valid := map[string][]byte{
		"single keys": []byte(`{"model":"claude-haiku-4-5","messages":[]}`),
		"nested matching child key names": []byte(`{
			"model":"claude-haiku-4-5",
			"metadata":{"model":"nested-ok"},
			"messages":[{"role":"user","content":"hi","model":"nested-ok"}]
		}`),
	}
	for name, body := range valid {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, ValidateJSONObject(body))
		})
	}
}

func TestHashCanonicalJSONDeepArgumentsBounded(t *testing.T) {
	deepArgs := strings.Repeat("[", 500_000) + strings.Repeat("]", 500_000)
	start := time.Now()
	got := hashCanonicalJSON(deepArgs)
	elapsed := time.Since(start)

	wantSum := sha256.Sum256([]byte(deepArgs))
	assert.Equal(t, hex.EncodeToString(wantSum[:]), got)
	assert.Less(t, elapsed, 2*time.Second, "deep arguments hashing must stay bounded")

	h1 := hashCanonicalJSON(`{"b":1,"a":{"d":2,"c":3}}`)
	h2 := hashCanonicalJSON(`{"a":{"c":3,"d":2},"b":1}`)
	assert.Equal(t, h1, h2, "normal objects with reordered keys must produce identical canonical hashes")

	var wide, wideReversed strings.Builder
	wide.WriteByte('{')
	wideReversed.WriteByte('{')
	for i := 500; i >= 0; i-- {
		if i < 500 {
			wide.WriteByte(',')
			wideReversed.WriteByte(',')
		}
		fmt.Fprintf(&wide, `"k%04d":%d`, i, i)
		reversedKey := 500 - i
		fmt.Fprintf(&wideReversed, `"k%04d":%d`, reversedKey, reversedKey)
	}
	wide.WriteByte('}')
	wideReversed.WriteByte('}')
	assert.Equal(t, hashCanonicalJSON(wide.String()), hashCanonicalJSON(wideReversed.String()), "wide objects with reordered keys must hash identically")
}

func TestOpenAIMediaRequirementsDeepBodyBounded(t *testing.T) {
	deep := nestedJSONObject(20_000)
	start := time.Now()
	audio, files := openAIMediaRequirements(deep)
	assert.False(t, audio)
	assert.False(t, files)
	assert.Less(t, time.Since(start), 2*time.Second)

	normal := []byte(`{"messages":[{"role":"user","content":[{"type":"input_audio","data":"x"},{"type":"input_file","file_id":"f"}]}]}`)
	audio, files = openAIMediaRequirements(normal)
	assert.True(t, audio)
	assert.True(t, files)
}

func FuzzJSONNestingDepthExceeded(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"a":[1,2,{"b":"[[[{\"c\":1}]]]"}]}`))
	f.Add([]byte(`{"escaped":"\\\"[[[\\"}`))
	f.Add(nestedJSONObject(16))
	f.Add(nestedJSONObject(17))

	f.Fuzz(func(t *testing.T, data []byte) {
		if !json.Valid(data) {
			return
		}
		const limit = 16
		got := jsonNestingDepthExceeded(data, limit)
		want := encodingJSONMaxDepth(data) > limit
		if got != want {
			t.Fatalf("jsonNestingDepthExceeded(%q, %d) = %v, want %v", data, limit, got, want)
		}
	})
}

func encodingJSONMaxDepth(data []byte) int {
	dec := json.NewDecoder(bytes.NewReader(data))
	depth, maxDepth := 0, 0
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
				if depth > maxDepth {
					maxDepth = depth
				}
			case '}', ']':
				depth--
			}
		}
	}
	return maxDepth
}
