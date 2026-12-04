package requestcontext

import (
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

const codexInstallationIDField = "x-codex-installation-id"

func CodexInstallationID(h http.Header, body []byte) string {
	if id := normalizeCodexInstallationID(h.Get(codexInstallationIDField)); id != "" {
		return id
	}
	field := gjson.GetBytes(body, "client_metadata."+gjson.Escape(codexInstallationIDField))
	if field.Type != gjson.String {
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
