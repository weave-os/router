package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/server/middleware"
)

func TestBenchmarkRejectsInvalidKeysAndReportsStoreOutages(t *testing.T) {
	cfg := &middleware.ServingAdmissionConfig{Identity: policyregistry.WorkerIdentity{Target: policyregistry.TargetInternal}}
	for _, test := range []struct {
		token     string
		lookupErr error
		status    int
	}{
		{"rs_synthetic", context.DeadlineExceeded, http.StatusUnauthorized},
		{"rk_synthetic", nil, http.StatusUnauthorized},
		{"rk_synthetic", context.DeadlineExceeded, http.StatusServiceUnavailable},
	} {
		repo := &fakeAPIKeyRepository{lookupErr: test.lookupErr}
		svc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/benchmark/"+uuid.NewString()+"/v1/messages", nil)
		request.Header.Set(auth.RouterKeyHeader, test.token)
		response := httptest.NewRecorder()
		middleware.WithBenchmarkPin(http.NotFoundHandler(), cfg, svc).ServeHTTP(response, request)
		require.Equal(t, test.status, response.Code)
	}
}
