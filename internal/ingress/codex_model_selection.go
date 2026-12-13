package ingress

import (
	"context"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

const CodexModelCatalogHeader = "X-Weave-Codex-Model-Catalog"

func ApplyCodexModelPassthrough(ctx context.Context, header http.Header, requestedModel string) context.Context {
	if requestcontext.ClientIdentityFrom(ctx).ClientApp != requestcontext.ClientAppCodex {
		return ctx
	}
	model := strings.TrimSpace(requestedModel)
	if model == "" || requestcontext.IsCodexAutomaticModel(model) {
		return auth.WithoutClientModelPassthrough(ctx)
	}
	if header.Get(CodexModelCatalogHeader) == "1" {
		return auth.WithClientModelPassthrough(ctx)
	}
	return ctx
}

func CodexModelSwitched(header http.Header, conversion translate.ResponsesConversion) bool {
	if header.Get(requestcontext.CodexNativeModelPinHeader) != "1" {
		return false
	}
	return conversion.CodexModelSwitch ||
		(conversion.CodexModelInstructions && header.Get(CodexModelCatalogHeader) == "1")
}
