package requestcontext

import (
	"net/http"
	"strings"

	"weave-os/router/internal/jsonpath"
)

const codexInstallationIDField = "x-codex-installation-id"

func CodexInstallationID(h http.Header, body []byte) string {
	if id := normalizeCodexInstallationID(h.Get(codexInstallationIDField)); id != "" {
		return id
	}
	field := jsonpath.GetBytes(body, "client_metadata."+jsonpath.Escape(codexInstallationIDField))
	if field.Type != jsonpath.String {
		return ""
	}
	return normalizeCodexInstallationID(field.Str)
}

func normalizeCodexInstallationID(id string) string {
	if strings.IndexFunc(id, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return ""
	}
	return NormalizeClientIdentifier(id)
}
