package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/subscriptions/entitlement"
)

type unavailableEntitlements struct{ reads int }

func (u *unavailableEntitlements) Project(context.Context, entitlement.Entitlement) error { return nil }

func (u *unavailableEntitlements) Get(context.Context, entitlement.SubscriberID) (entitlement.Entitlement, error) {
	u.reads++
	return entitlement.Entitlement{}, errors.New("entitlement storage unavailable")
}

func TestModelListProductScopeOnlyLooksUpTheModelList(t *testing.T) {
	gin.SetMode(gin.TestMode)
	entitlements := &unavailableEntitlements{}
	engine := gin.New()
	engine.POST("/v1internal/rpc/:method", func(c *gin.Context) {
		c.Set("router_api_key", &auth.APIKey{ID: "33333333-3333-3333-3333-333333333333", CredentialSubjectID: "44444444-4444-4444-4444-444444444444"})
	}, withSubscriberPlanForModelListOnly(Features{SubscriberAllowance: entitlement.NewService(entitlements, nil)}), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	serve := func(method string) int {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/"+method, nil))
		return recorder.Code
	}

	assert.Equal(t, http.StatusOK, serve("loadCodeAssist"), "other Cloud Code RPCs pass through without an entitlement lookup")
	assert.Zero(t, entitlements.reads)
	assert.NotEqual(t, http.StatusOK, serve("fetchAvailableModels"), "the model list needs the subscriber's plan")
	assert.Equal(t, 1, entitlements.reads)
}
