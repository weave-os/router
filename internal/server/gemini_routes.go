package server

import (
	cloudcodeapi "weave-os/router/internal/api/cloudcode"
	geminiapi "weave-os/router/internal/api/gemini"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

func registerGeminiRoutes(group *gin.RouterGroup, authSvc *auth.Service, services Services) {
	generateContentHandler := geminiapi.GenerateContentHandler(services.GenerateContent, authSvc, services.ErrorVocab)
	rejectScoped := middleware.RejectDelegatedSessionModelScope()
	group.POST("/v1beta/models/:modelAction", rejectScoped, generateContentHandler)
	if services.CloudCode != nil {
		group.POST(requestcontext.RoutePathCloudCodeStream, rejectScoped, cloudcodeapi.StreamGenerateHandler(generateContentHandler))
	}
}
