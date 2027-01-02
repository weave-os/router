package proxy_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
)

const multipleGeminiCandidates = `"generationConfig":{"candidateCount":2},`

func TestGeminiCandidateCount_RoutesWithoutLosingCandidates(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(streamName(stream), func(t *testing.T) {
			for _, mode := range []proxy.TranslationCompatibilityMode{
				proxy.TranslationCompatibilityOff, proxy.TranslationCompatibilityShadow, proxy.TranslationCompatibilityEnforce,
			} {
				t.Run(string(mode), func(t *testing.T) { exerciseGeminiCandidatePolicies(t, stream, mode) })
			}
		})
	}
}

func exerciseGeminiCandidatePolicies(t *testing.T, stream bool, mode proxy.TranslationCompatibilityMode) {
	t.Helper()
	for _, tc := range []struct {
		name, config   string
		native, pinned bool
		status         int
		provider       string
		indexes        []int64
	}{
		{name: "default", status: 200, provider: providers.ProviderAnthropic, indexes: []int64{0}},
		{name: "single", config: `"generationConfig":{"candidateCount":1},`, status: 200, provider: providers.ProviderAnthropic, indexes: []int64{0}},
		{name: "multi-prefers-native", config: multipleGeminiCandidates, native: true, status: 200, provider: providers.ProviderGoogle, indexes: []int64{0, 1}},
		{name: "multi-native-unavailable", config: multipleGeminiCandidates, status: 503},
		{name: "multi-snake-case", config: `"generation_config":{"candidate_count":2},`, status: 503},
		{name: "default-foreign-pin", native: true, pinned: true, status: 200, provider: providers.ProviderAnthropic, indexes: []int64{0}},
		{name: "multi-foreign-pin", config: multipleGeminiCandidates, native: true, pinned: true, status: 200, provider: providers.ProviderGoogle, indexes: []int64{0, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := geminiCandidatePolicyHarness(t, stream, mode, tc.native)
			req := geminiCandidatePolicyRequest(stream, tc.config)
			if tc.pinned {
				seedGeminiCandidatePolicyPin(t, h, &req)
			}
			req.noTelemetry = tc.status != http.StatusOK
			trace := h.serve(t, ingressGemini, req)
			require.Equal(t, tc.status, trace.Response.Status)
			if tc.status != http.StatusOK {
				require.Empty(t, trace.Attempts)
				require.Equal(t, int64(tc.status), jsonpath.GetBytes(h.lastResponseBody, "error.code").Int())
				return
			}
			require.Len(t, trace.Attempts, 1)
			require.Equal(t, tc.provider, trace.Attempts[0].Provider)
			require.Equal(t, tc.indexes, completedGeminiCandidateIndexes(t, h.lastResponseBody, stream))
			if tc.pinned && tc.provider == providers.ProviderAnthropic {
				require.Empty(t, trace.Routes, "an eligible session force pin bypasses the scorer")
			}
			if tc.provider == providers.ProviderGoogle {
				outbound, err := json.Marshal(trace.Attempts[0].Body)
				require.NoError(t, err)
				require.Equal(t, int64(2), jsonpath.GetBytes(outbound, "generationConfig.candidateCount").Int())
			}
		})
	}
}

func geminiCandidatePolicyHarness(t *testing.T, stream bool, mode proxy.TranslationCompatibilityMode, native bool) *goldenHarness {
	t.Helper()
	sc := goldenScenario{ingress: ingressGemini, decisions: []router.Decision{goldenAnthropicDecision},
		upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(stream, "synthetic")}},
		configure: func(svc *proxy.Service, _ *goldenHarness) *proxy.Service {
			return svc.WithTranslationCompatibilityMode(mode)
		},
	}
	if native {
		sc.decisions = append(sc.decisions, goldenGeminiDecision)
		sc.upstreams[providers.ProviderGoogle] = []goldenStep{geminiCandidatePolicyResponse(stream)}
	}
	return newGoldenHarness(t, sc)
}

func geminiCandidatePolicyRequest(stream bool, config string) goldenRequest {
	return goldenRequest{
		body: "{" + config + `"contents":[{"role":"user","parts":[{"text":"synthetic"}]}]}`,
		path: goldenGeminiPath(stream), headers: map[string]string{"X-App": "antigravity"},
	}
}

func seedGeminiCandidatePolicyPin(t *testing.T, h *goldenHarness, req *goldenRequest) {
	t.Helper()
	const sessionID = "gemini-candidate-policy-fixture"
	req.headers["Session-Id"] = sessionID
	key := requestcontext.ConversationKey("golden-key", sessionID, requestcontext.ForceModelConversationKey, [16]byte{})
	pins := routingpolicy.NewForceModelPins(h.pins, h.clock.Now)
	require.NoError(t, pins.Set(t.Context(), key, uuid.MustParse(goldenInstallationID),
		goldenAnthropicDecision.Model, providers.ProviderAnthropic, "", ""))
}

func geminiCandidatePolicyResponse(stream bool) goldenStep {
	body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"a"}]},"index":0,"finishReason":"STOP"},` +
		`{"content":{"role":"model","parts":[{"text":"b"}]},"index":1,"finishReason":"STOP"}],` + goldenGeminiUsage + `}`
	if stream {
		return goldenOK("text/event-stream", []string{goldenSSE("", body)})
	}
	return goldenOK("application/json", []string{body})
}

func completedGeminiCandidateIndexes(t *testing.T, body []byte, stream bool) []int64 {
	t.Helper()
	frames := []string{string(body)}
	if stream {
		frames = nil
		for _, line := range strings.Split(string(body), "\n") {
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				frames = append(frames, data)
			}
		}
	}
	completed := map[int64]struct{}{}
	for _, frame := range frames {
		require.False(t, jsonpath.Get(frame, "error").Exists())
		for _, candidate := range jsonpath.Get(frame, "candidates").Array() {
			if candidate.Get("finishReason").Exists() {
				completed[candidate.Get("index").Int()] = struct{}{}
			}
		}
	}
	indexes := make([]int64, 0, len(completed))
	for index := range completed {
		indexes = append(indexes, index)
	}
	slices.Sort(indexes)
	return indexes
}

func TestGeminiCandidateCount_RetriesNativeProvider(t *testing.T) {
	sc := goldenScenario{ingress: ingressGemini, decisions: []router.Decision{goldenGeminiDecision},
		upstreams: map[string][]goldenStep{providers.ProviderGoogle: {
			goldenUpstreamError(503, `{"error":{"code":503,"status":"UNAVAILABLE"}}`), geminiCandidatePolicyResponse(true),
		}},
	}
	h := newGoldenHarness(t, sc)
	trace := h.serve(t, ingressGemini, geminiCandidatePolicyRequest(true, multipleGeminiCandidates))
	require.Equal(t, 200, trace.Response.Status)
	require.Len(t, trace.Attempts, 2)
	for _, attempt := range trace.Attempts {
		require.Equal(t, providers.ProviderGoogle, attempt.Provider)
	}
	require.Equal(t, []int64{0, 1}, completedGeminiCandidateIndexes(t, h.lastResponseBody, true))
}

func TestGeminiCandidateCount_ForcedEffortWithConfigAliases(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(streamName(stream), func(t *testing.T) {
			decision := goldenGeminiDecision
			decision.Effort = "low"
			sc := goldenScenario{ingress: ingressGemini, decisions: []router.Decision{decision},
				upstreams: map[string][]goldenStep{providers.ProviderGoogle: {geminiCandidatePolicyResponse(stream)}},
			}
			t.Run("disjoint settings reach native provider", func(t *testing.T) {
				h := newGoldenHarness(t, sc)
				req := geminiCandidatePolicyRequest(stream, `"generationConfig":{"temperature":0.3},"generation_config":{"candidateCount":2},`)
				trace := h.serve(t, ingressGemini, req)
				require.Equal(t, http.StatusOK, trace.Response.Status)
				require.Len(t, trace.Attempts, 1)
				outbound, err := json.Marshal(trace.Attempts[0].Body)
				require.NoError(t, err)
				require.Equal(t, int64(2), jsonpath.GetBytes(outbound, "generationConfig.candidateCount").Int())
				require.Equal(t, "0.3", jsonpath.GetBytes(outbound, "generationConfig.temperature").Raw)
				require.Equal(t, int64(1024), jsonpath.GetBytes(outbound, "generationConfig.thinkingConfig.thinkingBudget").Int())
				require.False(t, jsonpath.GetBytes(outbound, "generation_config").Exists())
				require.Equal(t, []int64{0, 1}, completedGeminiCandidateIndexes(t, h.lastResponseBody, stream))
			})
			t.Run("conflicting counts are rejected before dispatch", func(t *testing.T) {
				h := newGoldenHarness(t, sc)
				req := geminiCandidatePolicyRequest(stream, `"generationConfig":{"candidateCount":1},"generation_config":{"candidate_count":2},`)
				req.noTelemetry = true
				trace := h.serve(t, ingressGemini, req)
				require.Equal(t, http.StatusBadRequest, trace.Response.Status)
				require.Empty(t, trace.Attempts)
				require.Equal(t, "INVALID_ARGUMENT", jsonpath.GetBytes(h.lastResponseBody, "error.status").String())
				require.Contains(t, jsonpath.GetBytes(h.lastResponseBody, "error.message").String(), "generationConfig")
			})
		})
	}
}
