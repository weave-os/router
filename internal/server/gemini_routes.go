package server

import (
	cloudcodeapi "weave-os/router/internal/api/cloudcode"
	geminiapi "weave-os/router/internal/api/gemini"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
)

func registerGeminiRoutes(group *gin.RouterGroup, authSvc *auth.Service, services Services) {
	generateContentHandler := geminiapi.GenerateContentHandler(services.GenerateContent, authSvc, services.ErrorVocab)
	group.POST("/v1beta/models/:modelAction", generateContentHandler)
	if services.CloudCode != nil {
		group.POST(requestcontext.RoutePathCloudCodeStream, cloudcodeapi.StreamGenerateHandler(generateContentHandler))
	}
}
