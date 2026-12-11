package cloudcode_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/api/cloudcode"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/router/catalog"
)

const upstreamModelList = `{"models":{
 "gemini-4-hydrogen-high":{"displayName":"Gemini 4 Hydrogen (High)","model":"MODEL_PLACEHOLDER_M525","apiProvider":"API_PROVIDER_GOOGLE_GEMINI","quotaInfo":{"remainingFraction":1},"supportedMimeTypes":{"image/png":true}},
 "claude-opus-5-5-disabled":{"displayName":"Claude Opus 5.5","model":"MODEL_PLACEHOLDER_M1601","disabled":true},
 "claude-sonnet-4-6":{"displayName":"Claude Sonnet 4.6 (Google)","model":"MODEL_PLACEHOLDER_M40"}},
"defaultAgentModelId":"gemini-4-hydrogen-high",
"agentModelSorts":[{"displayName":"Recommended","groups":[{"modelIds":["gemini-4-hydrogen-high","claude-opus-5-5-disabled"]}]}],
"experimentIds":[106826239]}`

type modelListUpstream struct {
	status int
	body   string
}

func (u modelListUpstream) Forward(w http.ResponseWriter, _ *http.Request, _ string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", "1")
	w.WriteHeader(u.status)
	_, _ = w.Write([]byte(u.body))
}

func fetchModelList(t *testing.T, status int) *httptest.ResponseRecorder {
	t.Helper()
	return fetchModelListBody(t, status, upstreamModelList)
}

func fetchModelListBody(t *testing.T, status int, body string) *httptest.ResponseRecorder {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1internal/rpc/:method", cloudcode.RPCPassthroughHandler(modelListUpstream{status: status, body: body}))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/fetchAvailableModels", nil))
	return recorder
}

func TestModelListOffersRouterServedClaudeAndGPTModels(t *testing.T) {
	recorder := fetchModelList(t, http.StatusOK)
	require.Equal(t, http.StatusOK, recorder.Code)
	modelList := gjson.Parse(recorder.Body.String())

	for _, model := range catalog.AntigravityPickerModels {
		id := model.ID
		entry := modelList.Get("models." + gjson.Escape(id))
		require.True(t, entry.Exists(), id)
		assert.NotEmpty(t, entry.Get("displayName").String(), id)
		assert.False(t, entry.Get("disabled").Bool(), id)
		assert.Equal(t, `{"remainingFraction":1}`, entry.Get("quotaInfo").Raw, id)
		assert.Contains(t, modelList.Get("agentModelSorts.0.groups.0.modelIds").Raw, `"`+id+`"`)
	}
	assert.Equal(t, "API_PROVIDER_ANTHROPIC_VERTEX", modelList.Get("models.claude-opus-5-5.apiProvider").String())
	assert.Equal(t, "MODEL_PROVIDER_OPENAI", modelList.Get(`models.gpt-6\.2-sol.modelProvider`).String())
	assert.Equal(t, "Claude Sonnet 4.6 (Google)", modelList.Get("models.claude-sonnet-4-6.displayName").String(), "Google's own entries stay as served")
	assert.Equal(t, int64(106826239), modelList.Get("experimentIds.0").Int())

	assert.False(t, modelList.Get("models.claude-opus-5-5-disabled").Exists(), "a disabled entry the router serves is replaced")
	assert.NotContains(t, modelList.Get("agentModelSorts").Raw, "claude-opus-5-5-disabled")

	enums := map[string]string{}
	modelList.Get("models").ForEach(func(id, entry gjson.Result) bool {
		enum := entry.Get("model").String()
		assert.NotContains(t, enums, enum, "%s reuses %s's model enum", id.String(), enums[enum])
		enums[enum] = id.String()
		return true
	})
	assert.NotEqual(t, "1", recorder.Header().Get("Content-Length"))
}

func TestModelListRefusesAnOversizedUpstreamBody(t *testing.T) {
	recorder := fetchModelListBody(t, http.StatusOK, `{"models":{},"pad":"`+strings.Repeat("x", 5<<20)+`"}`)
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	assert.Less(t, recorder.Body.Len(), 1<<10)
}

func TestModelListLeavesUpstreamErrorsUntouched(t *testing.T) {
	recorder := fetchModelList(t, http.StatusUnauthorized)
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.JSONEq(t, upstreamModelList, recorder.Body.String())
}

func TestStreamGenerateServesRouterListedModelsAsPicked(t *testing.T) {
	for model, wantPicked := range map[string]bool{"gpt-6.2-sol": true, "claude-opus-5-5": true, "claude-opus-5-5-thinking": true, "gemini-4-hydrogen-high": false, "claude-sonnet-4-6": false} {
		t.Run(model, func(t *testing.T) {
			var picked bool
			serveStreamGenerate(t, `{"model":"`+model+`","request":{"contents":[]}}`, func(c *gin.Context) {
				picked = auth.ClientModelPassthroughFrom(c.Request.Context())
			})
			assert.Equal(t, wantPicked, picked)
		})
	}
}
