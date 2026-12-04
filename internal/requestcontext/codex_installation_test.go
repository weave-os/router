package requestcontext_test

import (
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/requestcontext"

	"github.com/stretchr/testify/assert"
)

func TestCodexInstallationID(t *testing.T) {
	const installationID = "11111111-2222-4333-8444-555555555555"
	tests := []struct {
		name    string
		headers http.Header
		body    string
		want    string
	}{
		{
			name:    "header",
			headers: http.Header{"X-Codex-Installation-Id": {installationID}},
			body:    `{"model":"gpt-5.5"}`,
			want:    installationID,
		},
		{
			name: "client metadata",
			body: `{"model":"gpt-5.5","client_metadata":{"x-codex-installation-id":"` + installationID + `"}}`,
			want: installationID,
		},
		{
			name:    "header wins over client metadata",
			headers: http.Header{"X-Codex-Installation-Id": {installationID}},
			body:    `{"client_metadata":{"x-codex-installation-id":"other"}}`,
			want:    installationID,
		},
		{
			name: "absent",
			body: `{"model":"gpt-5.5","client_metadata":{"x-codex-turn-metadata":"{}"}}`,
		},
		{
			name: "non-string metadata",
			body: `{"client_metadata":{"x-codex-installation-id":42}}`,
		},
		{
			name: "oversized identifier",
			body: `{"client_metadata":{"x-codex-installation-id":"` + strings.Repeat("a", requestcontext.MaxClientIdentifierLen+1) + `"}}`,
		},
		{
			name:    "control characters in header",
			headers: http.Header{"X-Codex-Installation-Id": {"\x1b[31m" + installationID}},
		},
		{
			name: "control characters in client metadata",
			body: `{"client_metadata":{"x-codex-installation-id":"line\nbreak"}}`,
		},
		{
			name: "invalid body",
			body: `not json`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			headers := tc.headers
			if headers == nil {
				headers = http.Header{}
			}
			assert.Equal(t, tc.want, requestcontext.CodexInstallationID(headers, []byte(tc.body)))
		})
	}
}
