package dispatch

import (
	"context"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/translate"
)

func ConvertInlineThinking(client providers.Client) providers.Client {
	return inlineThinkingClient{Client: client}
}

type inlineThinkingClient struct {
	providers.Client
}

func (c inlineThinkingClient) Unwrap() providers.Client { return c.Client }

func (c inlineThinkingClient) Proxy(ctx context.Context, decision router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	if prep.Endpoint != providers.EndpointChatCompletions || !catalog.NormalizeInlineThinkingFor(decision.Model) {
		return c.Client.Proxy(ctx, decision, prep, w, r)
	}
	writer := translate.NewInlineThinkingWriter(w)
	if err := c.Client.Proxy(ctx, decision, prep, writer, r); err != nil {
		return err
	}
	return writer.Finalize()
}
