package middleware

import (
	"bytes"
	"io"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func orgMonthlySpendBoundMicros(c *gin.Context) int64 {
	body, ok := readAndRestoreBody(c.Request)
	if !ok {
		return billing.EstimateOrgMonthlySpendBoundMicros("", 0, 0)
	}
	model, maxTokens := requestCostBoundInputs(body)
	return billing.EstimateOrgMonthlySpendBoundMicros(model, maxTokens, len(body)/bytesPerApproxToken)
}

const bytesPerApproxToken = 4

func readAndRestoreBody(r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, requestcontext.MaxRequestBodyBytes+1))
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil || len(body) > requestcontext.MaxRequestBodyBytes {
		return nil, false
	}
	return body, true
}

func requestCostBoundInputs(body []byte) (model string, maxTokens int) {
	model = gjson.GetBytes(body, "model").String()
	if router.IsRoutingModel(model) {
		model = ""
	}
	maxTokens = largestRequestedOutputTokens(body)
	return model, maxTokens
}

func largestRequestedOutputTokens(body []byte) int {
	largest := int64(0)
	for _, path := range []string{
		"max_tokens",
		"max_completion_tokens",
		"max_output_tokens",
		"generationConfig.maxOutputTokens",
	} {
		requested := gjson.GetBytes(body, path).Int()
		if requested > largest {
			largest = requested
		}
	}
	if largest > int64(billing.MaxOutputTokenBound) {
		largest = int64(billing.MaxOutputTokenBound)
	}
	return int(largest)
}
