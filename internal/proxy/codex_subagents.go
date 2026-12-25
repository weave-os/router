package proxy

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func codexChild(headers http.Header, body []byte) bool {
	return headers.Get("X-OpenAI-Subagent") == "collab_spawn" || headers.Get("X-Codex-Parent-Thread-Id") != "" ||
		headers.Get("X-Weave-Subagent-Type") != "" || translate.CodexSubagentPath(body) != ""
}

func codexPickerContext(ctx context.Context, s *Service, r *http.Request, body []byte, conversion translate.ResponsesConversion) (context.Context, *http.Request) {
	headers := r.Header
	if codexChild(headers, body) && weaveSubagentsEnabled(ctx, s, nil) {
		if headers.Get("X-Weave-Subagent-Type") == "" {
			r = r.Clone(ctx)
			r.Header.Set("X-Weave-Subagent-Type", "collab_spawn")
		}
		return auth.WithoutClientModelPassthrough(ctx), r
	}
	if ingress.CodexModelSwitched(headers, conversion) {
		return requestcontext.WithCodexSelectedModel(ctx, conversion.Model, body), r
	}
	return ctx, r
}

func weaveSubagentsEnabled(ctx context.Context, s *Service, env *translate.RequestEnvelope) bool {
	if clientSessionIDForRequest(ctx, env) == "" || !sessionpin.Enabled(ctx) {
		return false
	}
	key := deriveForceModelSessionKeyForRequest(ctx, env, requestcontext.APIKeyIDFromContext(ctx), [sessionpin.SessionKeyLen]byte{})
	enabled, err := routingpolicy.NewForceModelPins(s.pinStore, s.clock.Now).WeaveSubagents(ctx, key)
	if err != nil {
		observability.FromContext(ctx).Error("weave-subagents lookup failed", "err", err)
		return false
	}
	return enabled
}

func claudeSubagentPolicy(ctx context.Context) routingpolicy.StandInPassthroughInput {
	mode := auth.RoutingPolicyFrom(ctx).Mode
	_, blindActive := auth.BlindExperimentFrom(ctx)
	return routingpolicy.StandInPassthroughInput{
		PolicyPassthroughOrAssigned: mode == auth.RoutingPolicyPassthrough || mode == auth.RoutingPolicyAssigned,
		BlindExperimentActive:       blindActive,
	}
}

func claudeChild(headers http.Header, env *translate.RequestEnvelope) bool {
	return headers.Get("X-Claude-Code-Agent-Id") != "" || headers.Get("X-Weave-Subagent-Type") != "" || turntype.HasSubAgentMarker(env.MetadataUserID(), env.AnthropicBillingHeader())
}

func (c turnCommands) weaveSubagents(ctx context.Context, action string) error {
	ack := newCommandAcknowledgment(translate.CommandWeaveSubagents)
	reply := func(text string) error {
		return writeCommandOutcome(ctx, c.w, c.env, "Weave Router: "+text, ack.outcome, c.inputTokens)
	}
	app := requestcontext.ClientIdentityFrom(ctx).ClientApp
	command := requestcontext.DirectivePrefix(app) + "weave-subagents"
	native, _ := ctx.Value(nativeResponsesBodyContextKey{}).([]byte)
	child := codexChild(c.headers, native)
	if app == requestcontext.ClientAppClaudeCode {
		child = claudeChild(c.headers, c.env)
	}
	if action != "on" && action != "off" {
		ack.outcome.Disposition = translate.CommandRejected
		return reply("Use " + command + " on or " + command + " off.")
	}
	if c.s.pinStore == nil || !sessionpin.Enabled(ctx) || c.target.InstallationID == uuid.Nil || clientSessionIDForRequest(ctx, c.env) == "" || child {
		ack.outcome.Disposition = translate.CommandRejected
		return reply("Run " + command + " in a main chat with session storage enabled.")
	}
	if action == "on" && app == requestcontext.ClientAppClaudeCode && claudeSubagentPolicy(ctx).PolicyBlocksRouting() {
		ack.outcome.Disposition = translate.CommandRejected
		return reply("The current routing policy prevents automatic subagent routing.")
	}
	pins := routingpolicy.NewForceModelPins(c.s.pinStore, c.s.clock.Now)
	if action == "off" {
		enabled, err := pins.WeaveSubagents(ctx, c.forceModelSessionKey)
		if err != nil {
			return err
		}
		if !enabled {
			return reply("weave-subagents off. Already off for this chat.")
		}
		if err := pins.Clear(ctx, c.target.InstallationID, c.forceModelSessionKey); err != nil {
			return err
		}
	} else {
		if err := c.s.clearLegacyForceModelPins(ctx, c.target.Strategy, c.target.InstallationID, c.target.SessionKey); err != nil {
			return err
		}
		if err := pins.EnableWeaveSubagents(ctx, c.target.InstallationID, c.forceModelSessionKey); err != nil {
			return err
		}
		ack.outcome.Pin.Transition = translate.PinCleared
	}
	c.s.recordAgreementShadowCommandBoundary(ctx, c.target.InstallationID, c.target.SessionKey, ack.outcome.ID)
	c.GrantContinuation(ctx)
	if action == "off" {
		return reply("weave-subagents off. Normal routing restored for this chat.")
	}
	return reply("weave-subagents on. This chat follows the model picker. Weave routes subagents automatically. Use " + command + " off to reset.")
}
