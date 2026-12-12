package server

import (
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

func registerInternalSubscriptions(engine *gin.Engine, group *gin.RouterGroup, authSvc *auth.Service, features Features, cfg internalauth.Config, subscriptionScope gin.HandlerFunc) {
	if !authSvc.SubscriptionAccountsEnabled() {
		return
	}
	group.GET("/subscription-accounts/:subscriberID", subscriptionScope, admin.InternalListSubscriptionAccountsHandler(authSvc))
	group.PATCH("/subscription-accounts/:subscriberID/:accountID", subscriptionScope, admin.InternalUpdateSubscriptionAccountHandler(authSvc))
	group.DELETE("/subscription-accounts/:subscriberID/:accountID", subscriptionScope, admin.InternalDeleteSubscriptionAccountHandler(authSvc))
	providerBoundGroup := engine.Group("/internal/v1", middleware.WithTimeout(time.Minute), middleware.WithInternalServiceAuth(cfg))
	if features.SubscriptionRefresh != nil {
		providerBoundGroup.POST("/subscription-accounts/:subscriberID/:accountID/refresh", subscriptionScope, admin.InternalRefreshSubscriptionAccountHandler(features.SubscriptionRefresh))
	}
	if features.SubscriptionLogins != nil {
		group.POST("/subscription-logins/:subscriberID", subscriptionScope, admin.InternalStartSubscriptionLoginHandler(authSvc, features.SubscriptionLogins))
		group.POST("/subscription-logins/:subscriberID/complete", subscriptionScope, admin.InternalCompleteSubscriptionLoginHandler(authSvc, features.SubscriptionLogins))
		providerBoundGroup.POST("/subscription-access-tokens/:subscriberID", subscriptionScope, admin.InternalAddSubscriptionAccessTokenHandler(authSvc))
	}
}
