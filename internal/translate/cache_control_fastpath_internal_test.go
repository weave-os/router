package translate

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var fastPathBodySink []byte

func TestApplyAnthropicCachePolicyFastPathIsZeroAlloc(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"line1\u000aline2\u0009tab"}]}]}`)
	require.False(t, mayContainCacheControl(body))

	var out []byte
	var err error
	allocs := testing.AllocsPerRun(1000, func() {
		out, err = applyAnthropicCachePolicy(body, false)
		fastPathBodySink = out
	})

	require.NoError(t, err)
	require.Zero(t, allocs)
	require.Equal(t, body, out)
}

func TestApplyAnthropicCachePolicyFastPathRejectsInvalidJSON(t *testing.T) {
	for _, body := range []string{`{`, `{} null`, `{} {"extra":true}`, `[]`, `"text"`, `123`} {
		t.Run(body, func(t *testing.T) {
			_, err := applyAnthropicCachePolicy([]byte(body), false)
			require.Error(t, err)
		})
	}
}

func TestApplyAnthropicCachePolicyFastPathRejectsUnicodeEscapedKeys(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache\u005fcontrol":{"type":"bad"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","\u0063ache_control":{"type":"bad"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_cont\u0072ol":{"type":"bad"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_con\u0074rol":{"type":"bad"}}]}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			_, err := applyAnthropicCachePolicy([]byte(body), false)
			require.ErrorIs(t, err, ErrAnthropicCacheControlInvalid)
		})
	}
}

func TestAnthropicRequestCacheTTL1hFastPath(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"line1\u000aline2\u0009tab"}]}]}`)
	require.False(t, mayContainCacheControl(body))

	var got bool
	allocs := testing.AllocsPerRun(1000, func() {
		got = AnthropicRequestCacheTTL1h(body)
	})
	require.Zero(t, allocs)
	require.False(t, got)

	for _, escaped := range []string{
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache\u005fcontrol":{"type":"ephemeral","ttl":"1h"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","\u0063ache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_cont\u0072ol":{"type":"ephemeral","ttl":"1h"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_con\u0074rol":{"type":"ephemeral","ttl":"1h"}}]}]}`,
	} {
		t.Run(escaped, func(t *testing.T) {
			require.True(t, AnthropicRequestCacheTTL1h([]byte(escaped)))
		})
	}
}
