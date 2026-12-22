package dispatch

import (
	"log/slog"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

type AnthropicRejectionRepair struct {
	Log     *slog.Logger
	Buffer  *PreludeBuffer
	Env     *translate.RequestEnvelope
	Headers http.Header
}

func (a AnthropicRejectionRepair) Retry(err error, opts translate.EmitOptions, send func(providers.PreparedRequest) error) error {
	if err == nil || preludeCommitted(a.Buffer) {
		return err
	}
	repaired, change, ok := repairAnthropicRejection(err, opts)
	if !ok {
		return err
	}
	prep, emitErr := a.Env.PrepareAnthropic(a.Headers, repaired)
	if emitErr != nil {
		a.Log.Error("Failed to re-emit Anthropic body "+change, "err", emitErr)
		return err
	}
	a.Log.Warn("Retrying Anthropic request "+change+" after upstream rejected it", "model", opts.TargetModel, "provider", opts.TargetProvider)
	if a.Buffer != nil {
		a.Buffer.Discard()
	}
	return send(prep)
}

func repairAnthropicRejection(err error, opts translate.EmitOptions) (translate.EmitOptions, string, bool) {
	switch {
	case providers.IsUpstreamOutputConfigFormatRejection(err):
		opts.StripOutputConfigFormat = true
		return opts, "without output_config.format", true
	case providers.IsUpstreamThinkingBlockSignatureRejection(err) && !translate.StripsThinkingHistory(opts):
		opts.StripThinkingHistory = true
		return opts, "without thinking history", true
	default:
		return opts, "", false
	}
}
