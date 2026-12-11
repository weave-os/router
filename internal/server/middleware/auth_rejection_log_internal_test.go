package middleware

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleAuthError_LogsTypedRejectionReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := map[string]struct {
		err    error
		reason auth.RejectionReason
	}{
		"invalid prefix":          {auth.ErrInvalidPrefix, auth.RejectionInvalidPrefix},
		"wrong scope":             {auth.ErrWrongKeyScope, auth.RejectionWrongKeyScope},
		"untyped invalid token":   {auth.ErrInvalidToken, auth.RejectionInvalidToken},
		"personal credential off": {auth.ErrPersonalCredentialRequired, auth.RejectionPersonalCredentialRequired},
		"typed jwt rejection":     {&auth.RejectionError{Reason: auth.RejectionExpired, Sentinel: auth.ErrInvalidToken}, auth.RejectionExpired},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequestWithContext(observability.WithLogger(t.Context(), logger), http.MethodPost, "/v1/route", nil)

			handleAuthError(c, tc.err)

			assert.Equal(t, http.StatusUnauthorized, recorder.Code)
			var entry map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
			assert.Equal(t, slog.LevelInfo.String(), entry["level"])
			assert.Equal(t, string(tc.reason), entry["reason"])
		})
	}
}
