package providers

import (
	"errors"
	"strings"

	"github.com/tidwall/gjson"
)

func UpstreamErrorHasCode(err error, code string) bool {
	var buffered *UpstreamErrorResponse
	if !errors.As(err, &buffered) {
		return false
	}
	for _, path := range []string{"error.code", "code", "error.type", "type"} {
		if strings.EqualFold(gjson.GetBytes(buffered.Body, path).String(), code) {
			return true
		}
	}
	return false
}
