package ingress

import (
	"context"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

type OpenAIChat struct{}

var _ Adapter = OpenAIChat{}

func (OpenAIChat) Format() translate.Format { return translate.FormatOpenAI }

func (OpenAIChat) TraceBody(body []byte) []byte { return body }

func (OpenAIChat) CheckTarget(string) error { return nil }

func (OpenAIChat) Parse(ctx context.Context, body []byte) (*translate.RequestEnvelope, []byte, error) {
	stage := timing.PathFrom(ctx).Start(timing.RequestParsing)
	defer stage.End()
	if strippedBody, stripErr := translate.StripFeedbackFooterFromMessages(body); stripErr != nil {
		observability.FromContext(ctx).Error("Failed to strip feedback footer from OpenAI messages", "err", stripErr)
	} else {
		body = strippedBody
	}
	env, err := translate.ParseOpenAI(body)
	return env, body, err
}
