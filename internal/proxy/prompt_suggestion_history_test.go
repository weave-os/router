package proxy_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
)

const (
	strongModel = "claude-opus-5-5"
	middleModel = "claude-sonnet-5-5"
	smallModel  = "claude-haiku-5-5"

	promptSuggestion = "[SUGGESTION MODE: Suggest what the user might naturally type next into Claude Code.]\n\nReply with ONLY the suggestion."
)

var longOpening = "redesign the scheduler " + strings.Repeat("context ", 15_000)

type stagedRouter struct{ pick router.Decision }

func (r *stagedRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return r.pick, nil
}

func ratedPick(provider, model, group string, confidence float32) router.Decision {
	reason := "hmm_policy(label=" + group + ")"
	if group == "low" {
		reason = "hmm_policy:tool_execution(label=low)"
	}
	return router.Decision{Provider: provider, Model: model, Reason: reason, Metadata: &router.RoutingMetadata{
		Strategy: string(router.StrategyHMMEmbedding), RouteID: "route", PolicyGroup: group, ChosenScore: confidence,
	}}
}

func claudePick(model, group string, confidence float32) router.Decision {
	return ratedPick(providers.ProviderAnthropic, model, group, confidence)
}

type ratedConversation struct {
	t         *testing.T
	harness   *goldenHarness
	rater     *stagedRouter
	ingress   string
	clientApp string
	system    string
}

func newRatedConversation(t *testing.T, ingress, clientApp string, upstreams map[string][]goldenStep) *ratedConversation {
	t.Helper()
	c := &ratedConversation{t: t, rater: &stagedRouter{}, ingress: ingress, clientApp: clientApp}
	c.harness = newGoldenHarness(t, goldenScenario{ingress: ingress, upstreams: upstreams, configure: func(svc *proxy.Service, _ *goldenHarness) *proxy.Service {
		return svc.WithPolicyStrategy(policy.StrategySpec{Strategy: router.StrategyHMMEmbedding, Router: c.rater, Capabilities: policy.Capabilities{AuthoritativePerTurnSelection: true}})
	}})
	return c
}

func (c *ratedConversation) requestContext(ctx context.Context) context.Context {
	return router.WithStrategy(requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: c.clientApp, SessionID: "session"}), router.StrategyHMMEmbedding)
}

func (c *ratedConversation) serve(pick router.Decision, body string, headers map[string]string) string {
	c.t.Helper()
	c.rater.pick = pick
	trace := c.harness.serve(c.t, c.ingress, goldenRequest{body: body, advance: 20 * time.Second, decorateContext: c.requestContext, headers: headers})
	return trace.Response.Headers["X-Router-Model"]
}

func (c *ratedConversation) message(stream bool, pick router.Decision, messages ...string) string {
	c.t.Helper()
	return c.serve(pick, fmt.Sprintf(`{"model":"weave-auto","stream":%t,"max_tokens":32000,"system":[{"type":"text","text":%q}],"tools":%s,"messages":[%s]}`, stream, c.system+"You are a coding agent.", goldenConversationTools, strings.Join(messages, ",")), nil)
}

func (c *ratedConversation) routeOnly(pick router.Decision, messages ...string) string {
	c.t.Helper()
	c.harness.clock.Advance(20 * time.Second)
	c.rater.pick = pick
	ctx := context.WithValue(c.requestContext(context.Background()), requestcontext.APIKeyIDContextKey{}, "golden-key")
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, goldenInstallationID)
	ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "golden-org")
	ctx = flags.WithOverrides(ctx, flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
	headers := http.Header{}
	headers.Set(requestcontext.ClaudeCodeSessionHeader, "session")
	routed, err := c.harness.svc.RouteAnthropicRequest(ctx, []byte(fmt.Sprintf(`{"model":"weave-auto","stream":true,"max_tokens":32000,"tools":%s,"messages":[%s]}`, goldenConversationTools, strings.Join(messages, ","))), headers)
	require.NoError(c.t, err)
	return routed.Model
}

func (c *ratedConversation) history() sessionpin.Pin {
	c.t.Helper()
	c.harness.rec.mu.Lock()
	defer c.harness.rec.mu.Unlock()
	var rows []sessionpin.Pin
	for key, pin := range c.harness.pins.pins {
		if strings.HasSuffix(key, "_hmm_history") {
			rows = append(rows, pin)
		}
	}
	require.Len(c.t, rows, 1)
	return rows[0]
}

func claudeReplies() map[string][]goldenStep {
	return map[string][]goldenStep{providers.ProviderAnthropic: {goldenOK("application/json", []string{
		`{"id":"msg_up","type":"message","role":"assistant","model":"upstream","content":[{"type":"text","text":"reply"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"cache_read_input_tokens":29000,"cache_creation_input_tokens":900,"output_tokens":80}}`})}}
}

func (c *ratedConversation) messageNonStreaming(pick router.Decision, messages ...string) string {
	c.t.Helper()
	return c.message(false, pick, messages...)
}

func TestPromptSuggestionLeavesConversationModelAndVotesAlone(t *testing.T) {
	opening, done, runTests, pass, proceed := conversationUser(longOpening), conversationAssistant("done"), conversationUser("run the tests"), conversationAssistant("they pass"), conversationUser("go do it")
	for _, endpoint := range []struct {
		name             string
		suggestionSystem string
		send             func(*ratedConversation, router.Decision, ...string) string
	}{
		{name: "messages", send: (*ratedConversation).messageNonStreaming},
		{name: "messages marked as a subagent", suggestionSystem: "x-anthropic-billing-header: cc_version=2.1.358.abc; cc_entrypoint=cli; cc_is_subagent=true;\n", send: (*ratedConversation).messageNonStreaming},
		{name: "route", send: (*ratedConversation).routeOnly},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			c := newRatedConversation(t, ingressAnthropicHTTP, requestcontext.ClientAppClaudeCode, claudeReplies())
			suggest := func(messages ...string) string {
				c.system = endpoint.suggestionSystem
				defer func() { c.system = "" }()
				return endpoint.send(c, claudePick(smallModel, "low", .80), append(messages, conversationUser(promptSuggestion))...)
			}
			require.Equal(t, strongModel, endpoint.send(c, claudePick(strongModel, "high", .60), opening))
			firstTurn := c.history()
			require.Equal(t, strongModel, suggest(opening, done), "the first easier rating is held")
			assert.Equal(t, firstTurn, c.history())

			require.Equal(t, strongModel, endpoint.send(c, claudePick(smallModel, "low", .60), opening, done, runTests))
			lastRealTurn := c.history()
			require.Equal(t, 1, lastRealTurn.ConsecutiveDowngradeVotes)

			suggest(opening, done, runTests, pass)

			assert.Equal(t, lastRealTurn, c.history())
			assert.Equal(t, strongModel, endpoint.send(c, claudePick(middleModel, "medium", .36), opening, done, runTests, pass, proceed))
		})
	}
}

func TestShortHeldPromptSuggestionKeepsConversationHistoryLive(t *testing.T) {
	compatReply := func(outputTokens int, text string) goldenStep {
		frames := goldenCompatStream(goldenCompatWire, text)
		frames[3] = goldenSSE("", fmt.Sprintf(`{"id":"chatcmpl-up","object":"chat.completion.chunk","model":%q,"choices":[],"usage":{"prompt_tokens":30000,"completion_tokens":%d,"total_tokens":%d}}`, goldenCompatWire, outputTokens, 30000+outputTokens))
		return goldenOK("text/event-stream", frames)
	}
	opening, done := conversationUser(longOpening), conversationAssistant("done")
	for _, shortReply := range []struct {
		name         string
		lastUserText string
		staysLive    bool
	}{
		{name: "prompt suggestion", lastUserText: promptSuggestion, staysLive: true},
		{name: "ordinary turn", lastUserText: "anything else?", staysLive: false},
	} {
		t.Run(shortReply.name, func(t *testing.T) {
			c := newRatedConversation(t, ingressAnthropicHTTP, requestcontext.ClientAppClaudeCode, map[string][]goldenStep{
				providers.ProviderAnthropic: {goldenOK("text/event-stream", goldenAnthropicStream("upstream", "done"))},
				providers.ProviderFireworks: {compatReply(80, "done"), compatReply(4, "run the tests"), compatReply(80, "ok")},
			})
			require.Equal(t, goldenCompatModel, c.message(true, ratedPick(providers.ProviderFireworks, goldenCompatModel, "medium", .80), opening))
			firstTurn := c.history()

			require.Equal(t, goldenCompatModel, c.message(true, claudePick(strongModel, "high", .40), opening, done, conversationUser(shortReply.lastUserText)))

			assert.Equal(t, shortReply.staysLive, c.history().PinnedUntil.After(c.harness.clock.Now()))
			assert.Equal(t, shortReply.staysLive, assert.ObjectsAreEqual(firstTurn, c.history()))
		})
	}
}

func TestOrdinaryTurnsStillRecordConversationHistory(t *testing.T) {
	opening := conversationUser(longOpening)
	toolUse, toolResult := conversationToolUse("toolu_1", "Bash", `{"command":"ls"}`), conversationToolResult("toolu_1", "a.go")
	quotesMarker := conversationUser("why does the log say [SUGGESTION MODE: Suggest what the user might naturally type next]?")
	for name, send := range map[string]func(*ratedConversation, router.Decision, ...string) string{
		"messages": (*ratedConversation).messageNonStreaming,
		"route":    (*ratedConversation).routeOnly,
	} {
		t.Run(name, func(t *testing.T) {
			c := newRatedConversation(t, ingressAnthropicHTTP, requestcontext.ClientAppClaudeCode, claudeReplies())
			require.Equal(t, strongModel, send(c, claudePick(strongModel, "high", .60), opening))

			require.Equal(t, strongModel, send(c, claudePick(smallModel, "low", .60), opening, toolUse, toolResult))
			assert.Equal(t, 1, c.history().ConsecutiveDowngradeVotes)

			require.Equal(t, smallModel, send(c, claudePick(smallModel, "low", .60), opening, toolUse, toolResult, conversationAssistant("done"), quotesMarker))
			assert.Equal(t, smallModel, c.history().LastServedModel)
		})
	}
}

func TestCodexReviewerKeepsItsModelAcrossRequests(t *testing.T) {
	frames := goldenResponsesStream("upstream", "reply")
	frames[4] = strings.Replace(frames[4], `"input_tokens":12,"output_tokens":7`, `"input_tokens":30000,"input_tokens_details":{"cached_tokens":29000},"output_tokens":80`, 1)
	c := newRatedConversation(t, ingressResponses, requestcontext.ClientAppCodex, map[string][]goldenStep{providers.ProviderOpenAI: {goldenOK("text/event-stream", frames)}})
	review := func(pick router.Decision) string {
		return c.serve(pick, fmt.Sprintf(`{"model":"codex-auto-review","stream":true,"store":false,"instructions":"synthetic instructions","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":%s}]}]}`, quoteJSON("The following is the Codex agent history "+longOpening)), map[string]string{"User-Agent": goldenCodexUserAgent})
	}
	require.Equal(t, "gpt-6.1-terra", review(ratedPick(providers.ProviderOpenAI, "gpt-6.1-terra", "medium", .80)))

	assert.Equal(t, "gpt-6.1-terra", review(ratedPick(providers.ProviderOpenAI, "gpt-6.1-sol", "high", .40)))
	assert.Equal(t, "gpt-6.1-terra", review(ratedPick(providers.ProviderOpenAI, "gpt-6-luna", "low", .80)))
}
