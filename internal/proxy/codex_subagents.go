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
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func codexChild(headers http.Header, body []byte) bool {
	return headers.Get("X-OpenAI-Subagent") == "collab_spawn" || headers.Get("X-Codex-Parent-Thread-Id") != "" ||
		headers.Get("X-Weave-Subagent-Type") != "" || translate.CodexSubagentPath(body) != ""
}

func codexPickerContext(ctx context.Context, s *Service, r *http.Request, body []byte, conversion translate.ResponsesConversion) (context.Context, *http.Request) {
	headers := r.Header
	if requestcontext.ClientIdentityFrom(ctx).SessionID != "" && codexChild(headers, body) {
		key := deriveForceModelSessionKeyForRequest(ctx, nil, requestcontext.APIKeyIDFromContext(ctx), [sessionpin.SessionKeyLen]byte{})
		enabled, err := routingpolicy.NewForceModelPins(s.pinStore, s.clock.Now).WeaveSubagents(ctx, key)
		if err != nil {
			observability.FromContext(ctx).Error("weave-subagents lookup failed", "err", err)
		} else if enabled {
			if headers.Get("X-Weave-Subagent-Type") == "" {
				r = r.Clone(ctx)
				r.Header.Set("X-Weave-Subagent-Type", "collab_spawn")
			}
			return auth.WithoutClientModelPassthrough(ctx), r
		}
	}
	if ingress.CodexModelSwitched(headers, conversion) {
		return requestcontext.WithCodexSelectedModel(ctx, conversion.Model, body), r
	}
	return ctx, r
}

func (c turnCommands) weaveSubagents(ctx context.Context, action string) error {
	ack := newCommandAcknowledgment(translate.CommandWeaveSubagents)
	reply := func(text string) error {
		return writeCommandOutcome(ctx, c.w, c.env, "Weave Router: "+text, ack.outcome, c.inputTokens)
	}
	native, _ := ctx.Value(nativeResponsesBodyContextKey{}).([]byte)
	if action != "on" && action != "off" {
		ack.outcome.Disposition = translate.CommandRejected
		return reply("Use $weave-subagents on or $weave-subagents off.")
	}
	if c.s.pinStore == nil || !sessionpin.Enabled(ctx) || c.target.InstallationID == uuid.Nil || requestcontext.ClientIdentityFrom(ctx).SessionID == "" || codexChild(c.headers, native) {
		ack.outcome.Disposition = translate.CommandRejected
		return reply("Run $weave-subagents in a main Codex chat with session storage enabled.")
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
	return reply("weave-subagents on. This chat follows the Codex model picker. Weave routes subagents automatically. Use $weave-subagents off to reset.")
}
