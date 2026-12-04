package requestcontext

import (
	"net/http"

	"github.com/tidwall/gjson"
)

const codexInstallationIDField = "x-codex-installation-id"

func CodexInstallationID(h http.Header, body []byte) string {
	if id := NormalizeClientIdentifier(h.Get(codexInstallationIDField)); id != "" {
		return id
	}
	field := gjson.GetBytes(body, "client_metadata."+gjson.Escape(codexInstallationIDField))
	if field.Type != gjson.String {
		return ""
	}
	return NormalizeClientIdentifier(field.Str)
}
