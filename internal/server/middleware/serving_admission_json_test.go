package middleware

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
)

func TestServingAdmissionJSONObjectCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"minimal", `{}`},
		{"duplicate keys", `{"x":1,"x":[{},[]]}`},
		{"invalid UTF-8 in a string", "{\"x\":\"\xff\"}"},
		{"unpaired surrogate", `{"x":"\uD800"}`},
		{"huge exponent", `{"x":1e9999}`},
		{"maximum depth", `{"x":` + strings.Repeat("[", 9999) + "0" + strings.Repeat("]", 9999) + "}"},
		{"too deep", `{"x":` + strings.Repeat("[", 10000) + "0" + strings.Repeat("]", 10000) + "}"},
		{"leading whitespace", " \t\r\n{}"},
		{"leading non-JSON whitespace", "\u00a0{}"},
		{"trailing non-JSON whitespace", "{}\u00a0"},
		{"null", `null`},
		{"array", `[]`},
		{"scalar", `true`},
		{"empty", ``},
		{"whitespace", " \t\r\n"},
		{"BOM", "\ufeff{}"},
		{"trailing value", `{} {}`},
		{"unclosed object", `{"x":[]`},
		{"invalid escape", `{"x":"\z"}`},
		{"invalid number", `{"x":01}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var legacy map[string]json.RawMessage
			isJSONObject := json.Unmarshal([]byte(tc.body), &legacy) == nil && legacy != nil
			cfg, admitted, _, _ := admissionMiddlewareFixture(t)
			store := &directAdmissionStore{assertion: admitted}
			var err error
			cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(store, 10, time.Minute, time.Now)
			require.NoError(t, err)
			cfg.Attribution = admissionAttributionFunc(func(_ context.Context, _ string, _ policyregistry.ServingAssertion) error { return nil })
			response := runAdmissionMiddlewareWithBody(t, cfg, admitted, tc.body, func(c *gin.Context) {
				body, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, tc.body, string(body))
				c.Status(http.StatusAccepted)
			})
			if isJSONObject {
				require.Equal(t, http.StatusAccepted, response.Code, response.Body.String())
				require.Equal(t, 1, store.calls)
			} else {
				require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
				require.JSONEq(t, `{"error":"invalid_request_body"}`, response.Body.String())
				require.Zero(t, store.calls)
			}
		})
	}
}
