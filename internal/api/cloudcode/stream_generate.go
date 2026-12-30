package cloudcode

import (
	"bytes"
	"io"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
)

const streamGenerateContentAction = ":streamGenerateContent"

func StreamGenerateHandler(generateContent gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		timing.PathFrom(c.Request.Context()).PrepareUntilDispatch()
		envelope, err := io.ReadAll(io.LimitReader(c.Request.Body, requestcontext.MaxRequestBodyBytes+1))
		if err != nil {
			writeCloudCodeError(c, http.StatusBadRequest, "Failed to read request body.")
			return
		}
		if len(envelope) > requestcontext.MaxRequestBodyBytes {
			writeCloudCodeError(c, http.StatusRequestEntityTooLarge, "Request body too large.")
			return
		}
		request, model := jsonpath.GetBytes(envelope, "request"), jsonpath.GetBytes(envelope, "model").String()
		if !request.IsObject() || model == "" {
			writeCloudCodeError(c, http.StatusBadRequest, "Request body must carry a model and a request object.")
			return
		}

		if catalog.IsAntigravityPickerModel(catalogModel(model)) {
			c.Request = c.Request.WithContext(auth.WithClientModelPassthrough(c.Request.Context()))
		}
		c.Request.Header.Set(requestcontext.CloudCodeAuthorizationHeader, c.Request.Header.Get("Authorization"))
		c.Request.Header.Set(requestcontext.CloudCodeProjectHeader, jsonpath.GetBytes(envelope, "project").String())
		c.Request.Header.Del("Authorization")
		c.Request.Body = io.NopCloser(bytes.NewReader([]byte(request.Raw)))
		c.Request.ContentLength = int64(len(request.Raw))
		c.Params = append(c.Params, gin.Param{Key: "modelAction", Value: catalogModel(model) + streamGenerateContentAction})
		writer := &responseEnvelopeWriter{ResponseWriter: c.Writer}
		c.Writer = writer
		generateContent(c)
		writer.finish()
	}
}

func writeCloudCodeError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": status, "message": message, "status": "INVALID_ARGUMENT"}})
}
