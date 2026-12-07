package cloudcode

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/subscriptions/entitlement"
)

const (
	fetchAvailableModelsOperation = "fetchAvailableModels"
	maxModelListBytes             = 4 << 20
)

var errModelListTooLarge = errors.New("cloud code model list exceeds the buffer limit")

type bufferedResponse struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func (r *bufferedResponse) Header() http.Header { return r.header }
func (r *bufferedResponse) Write(b []byte) (int, error) {
	if r.body.Len()+len(b) > maxModelListBytes {
		r.overflow = true
		return 0, errModelListTooLarge
	}
	return r.body.Write(b)
}
func (r *bufferedResponse) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func forwardModelList(c *gin.Context, upstream Upstream, upstreamPath string) {
	response := &bufferedResponse{header: http.Header{}}
	upstream.Forward(response, c.Request, upstreamPath)
	if response.overflow {
		writeCloudCodeError(c, http.StatusBadGateway, "Model list response too large.")
		return
	}
	if response.status == 0 {
		response.status = http.StatusOK
	}
	body := response.body.Bytes()
	if response.status == http.StatusOK {
		if augmented, err := addRouterModels(body, entitlement.ModelBoundaryFromContext(c.Request.Context())); err != nil {
			observability.FromGin(c).Warn("Failed to add router models to the Cloud Code model list", "err", err)
		} else {
			body = augmented
		}
	}
	for name, values := range response.header {
		c.Writer.Header()[name] = values
	}
	c.Writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	c.Writer.WriteHeader(response.status)
	_, _ = c.Writer.Write(body)
}
