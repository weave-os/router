package dispatch

import (
	"context"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func ReportToolChoiceDowngrade(client providers.Client, header http.Header) providers.Client {
	return toolChoiceDowngradeReporter{Client: client, header: header}
}

type toolChoiceDowngradeReporter struct {
	providers.Client
	header http.Header
}

func (c toolChoiceDowngradeReporter) Proxy(ctx context.Context, decision router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	c.report(prep)
	return c.Client.Proxy(ctx, decision, prep, w, r)
}

func (c toolChoiceDowngradeReporter) Passthrough(ctx context.Context, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	c.report(prep)
	return c.Client.Passthrough(ctx, prep, w, r)
}

func (c toolChoiceDowngradeReporter) report(prep providers.PreparedRequest) {
	ApplyToolChoiceDowngradeHeader(c.header, prep)
}

func ApplyToolChoiceDowngradeHeader(header http.Header, prep providers.PreparedRequest) {
	for _, transform := range prep.Stats.Transformations {
		if transform.Code == translate.TransformToolChoiceDowngraded {
			header.Set(requestcontext.HeaderRouterToolChoiceDowngraded, transform.Reason)
			return
		}
	}
	header.Del(requestcontext.HeaderRouterToolChoiceDowngraded)
}
