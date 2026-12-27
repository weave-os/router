package candidates

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/translate"
)

func TestExcludeAdvisorOutrankingModels_ExcludesModelsTheAdvisorCannotAdvise(t *testing.T) {
	available := map[string]struct{}{
		"claude-fable-5-2":  {},
		"claude-fable-5":    {},
		"claude-opus-5-5":   {},
		"claude-sonnet-5":   {},
		"claude-sonnet-4-5": {},
		"gpt-5.5":           {},
	}
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"Bash","input_schema":{"type":"object"}},{"type":"advisor_20260301","name":"advisor","model":"claude-opus-5-5-20260801"}]}`))
	require.NoError(t, err)

	out, modelsAdvisorCannotAdvise := ExcludeAdvisorOutrankingModels(env, map[string]struct{}{"claude-fable-5": {}}, available)
	assert.Equal(t, []string{"claude-fable-5", "claude-fable-5-2", "claude-sonnet-4-5"}, modelsAdvisorCannotAdvise,
		"already-excluded and unranked Claude models are reported so later re-admission keeps them out")
	assert.Equal(t, map[string]struct{}{"claude-fable-5": {}, "claude-fable-5-2": {}, "claude-sonnet-4-5": {}}, out)
}

func TestExcludeAdvisorOutrankingModels_NoAdvisorIsNoop(t *testing.T) {
	available := map[string]struct{}{"claude-fable-5-2": {}, "claude-opus-5-5": {}}
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"Bash","input_schema":{"type":"object"}}]}`))
	require.NoError(t, err)

	out, added := ExcludeAdvisorOutrankingModels(env, nil, available)
	assert.Nil(t, added)
	assert.Nil(t, out)
}

func TestSafetyExcludedModelsIncludesAdvisorOutranking(t *testing.T) {
	available := map[string]struct{}{"claude-fable-5-2": {}, "claude-opus-5-5": {}}
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"advisor_20260301","name":"advisor","model":"claude-opus-5-5"}]}`))
	require.NoError(t, err)

	_, advisorOutranking := ExcludeAdvisorOutrankingModels(env, nil, available)
	assert.Equal(t, map[string]struct{}{"claude-fable-5-2": {}}, SafetyExcludedModels(env, 0, nil, nil, available, advisorOutranking))
}

func TestAdvisorRejectsModel(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"advisor_20260301","name":"advisor","model":"claude-opus-5-5"}]}`))
	require.NoError(t, err)
	assert.True(t, AdvisorRejectsModel(env, "claude-fable-5-2"))
	assert.True(t, AdvisorRejectsModel(env, "claude-sonnet-4-5"), "unranked Claude models take no advisor")
	assert.False(t, AdvisorRejectsModel(env, "claude-opus-5"))
	assert.False(t, AdvisorRejectsModel(env, "gpt-5.5"))
}

func TestSonnet56AdvisorPairings(t *testing.T) {
	for _, tc := range []struct {
		advisor string
		reject  bool
	}{
		{"claude-sonnet-5-5", true},
		{"claude-sonnet-5-6", false},
		{"claude-opus-5-5", false},
	} {
		env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5-6","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"advisor_20260301","name":"advisor","model":"` + tc.advisor + `"}]}`))
		require.NoError(t, err)
		assert.Equal(t, tc.reject, AdvisorRejectsModel(env, "claude-sonnet-5-6"), tc.advisor)
		assert.False(t, AdvisorRejectsModel(env, "claude-sonnet-5-5"), tc.advisor)
		assert.Equal(t, tc.advisor != "claude-opus-5-5", AdvisorRejectsModel(env, "claude-opus-5-6"), tc.advisor)
	}
}
