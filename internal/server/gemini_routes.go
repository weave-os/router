package server

import (
	cloudcodeapi "weave-os/router/internal/api/cloudcode"
	geminiapi "weave-os/router/internal/api/gemini"
	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
)

func registerGeminiRoutes(group *gin.RouterGroup, authSvc *auth.Service, services Services) {
	generateContentHandler := geminiapi.GenerateContentHandler(services.GenerateContent, authSvc, services.ErrorVocab)
	group.POST("/v1beta/models/:modelAction", generateContentHandler)
	if services.CloudCode != nil {
		group.POST("/v1internal/rpc/streamGenerateContent", cloudcodeapi.StreamGenerateHandler(generateContentHandler))
	}
}
