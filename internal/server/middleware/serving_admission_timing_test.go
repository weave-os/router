package middleware_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/timing"
)

type slowUpload struct {
	io.Reader
	delay time.Duration
}

func (u slowUpload) Read(p []byte) (int, error) {
	n, err := u.Reader.Read(p)
	if err == io.EOF {
		time.Sleep(u.delay)
	}
	return n, err
}

func TestServingAdmissionLeavesClientUploadOutOfAdmissionTime(t *testing.T) {
	const uploadDelay = 25 * time.Millisecond
	gin.SetMode(gin.TestMode)
	synctest.Test(t, func(t *testing.T) {
		ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
		engine := gin.New()
		engine.POST("/v1/messages", middleware.WithServingAdmission(&middleware.ServingAdmissionConfig{}))
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", slowUpload{strings.NewReader("not json"), uploadDelay}))
		require.Equal(t, http.StatusBadRequest, response.Code)

		summary := path.Summary()
		require.Equal(t, uploadDelay, summary.Request.Stages[timing.RequestRead])
		require.Zero(t, summary.Request.Stages[timing.Admission])
	})
}
