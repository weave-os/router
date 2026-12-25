package translate_test

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func prepareOpenAIFromAnthropic(t *testing.T, inbound string, provider string) gjson.Result {
	t.Helper()
	env, err := translate.ParseAnthropic([]byte(inbound))
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(nil, translate.EmitOptions{
		TargetProvider: provider,
		TargetModel:    "deepseek/deepseek-v4-pro",
		Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
	})
	require.NoError(t, err)
	return gjson.ParseBytes(prep.Body)
}

func TestPrepareOpenAI_OpenRouterPreservesSystemCacheControl(t *testing.T) {
	body := prepareOpenAIFromAnthropic(t, `{"model":"claude-opus-4-7","max_tokens":64,"system":[{"type":"text","text":"cached prefix","cache_control":{"type":"ephemeral","ttl":"1h","scope":"global","evict_on_complete":true}}],"messages":[{"role":"user","content":"hi"}]}`, providers.ProviderOpenRouter)
	content := body.Get("messages.0.content")
	require.True(t, content.IsArray(), "system content must be parts so cache_control survives; body=%s", body.Raw)
	assert.Equal(t, "cached prefix", content.Get("0.text").String())
	assert.Equal(t, "ephemeral", content.Get("0.cache_control.type").String())
	assert.Equal(t, "1h", content.Get("0.cache_control.ttl").String())
	assert.False(t, content.Get("0.cache_control.scope").Exists(), "beta-only scope must be dropped; body=%s", body.Raw)
	assert.False(t, content.Get("0.cache_control.evict_on_complete").Exists(), "beta-only evict_on_complete must be dropped; body=%s", body.Raw)
}

func TestPrepareOpenAI_OpenRouterPreservesUserCacheControl(t *testing.T) {
	body := prepareOpenAIFromAnthropic(t, `{"model":"claude-opus-4-7","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"cached context","cache_control":{"type":"ephemeral","ttl":"1h","scope":"global"}}]}]}`, providers.ProviderOpenRouter)
	content := body.Get("messages.0.content")
	require.True(t, content.IsArray(), "single cached text part must not collapse to a plain string; body=%s", body.Raw)
	assert.Equal(t, "cached context", content.Get("0.text").String())
	assert.Equal(t, "ephemeral", content.Get("0.cache_control.type").String())
	assert.Equal(t, "1h", content.Get("0.cache_control.ttl").String())
	assert.False(t, content.Get("0.cache_control.scope").Exists(), "beta-only scope must be dropped; body=%s", body.Raw)
}

func TestPrepareOpenAI_OpenRouterSystemPartsPreserveBlockSeparators(t *testing.T) {
	body := prepareOpenAIFromAnthropic(t, `{"model":"claude-opus-4-7","max_tokens":64,"system":[{"type":"text","text":"first block"},{"type":"text","text":"second block","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]}`, providers.ProviderOpenRouter)
	content := body.Get("messages.0.content")
	require.True(t, content.IsArray(), "body=%s", body.Raw)
	assert.Equal(t, "first block", content.Get("0.text").String())
	assert.Equal(t, "\nsecond block", content.Get("1.text").String())
	assert.Equal(t, "ephemeral", content.Get("1.cache_control.type").String())
}

func TestPrepareOpenAI_OpenRouterDropsInvalidCacheControlValues(t *testing.T) {
	body := prepareOpenAIFromAnthropic(t, `{"model":"claude-opus-4-7","max_tokens":64,"system":[{"type":"text","text":"bad type","cache_control":{"type":"bogus","ttl":"1h"}},{"type":"text","text":"bad ttl","cache_control":{"type":"ephemeral","ttl":"9x"}}],"messages":[{"role":"user","content":"hi"}]}`, providers.ProviderOpenRouter)
	content := body.Get("messages.0.content")
	require.True(t, content.IsArray(), "body=%s", body.Raw)
	assert.False(t, content.Get("0.cache_control").Exists(), "non-ephemeral type must be dropped; body=%s", body.Raw)
	assert.Equal(t, "ephemeral", content.Get("1.cache_control.type").String())
	assert.False(t, content.Get("1.cache_control.ttl").Exists(), "unsupported ttl must be dropped; body=%s", body.Raw)
}

func TestPrepareOpenAI_NonOpenRouterStillFlattensCacheControl(t *testing.T) {
	body := prepareOpenAIFromAnthropic(t, `{"model":"claude-opus-4-7","max_tokens":64,"system":[{"type":"text","text":"cached prefix","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"cached context","cache_control":{"type":"ephemeral"}}]}]}`, providers.ProviderFireworks)
	assert.NotContains(t, body.Raw, "cache_control")
	assert.Equal(t, "cached prefix", body.Get("messages.0.content").String())
	assert.Equal(t, "cached context", body.Get("messages.1.content").String())
}

func TestPrepareOpenAI_OpenRouterWithoutCacheControlStaysFlat(t *testing.T) {
	body := prepareOpenAIFromAnthropic(t, `{"model":"claude-opus-4-7","max_tokens":64,"system":[{"type":"text","text":"plain prefix"}],"messages":[{"role":"user","content":[{"type":"text","text":"plain context"}]}]}`, providers.ProviderOpenRouter)
	assert.Equal(t, "plain prefix", body.Get("messages.0.content").String())
	assert.Equal(t, "plain context", body.Get("messages.1.content").String())
}
