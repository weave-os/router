package ingress

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
)

func RejectedFieldUnchanged(err error, inbound, sent []byte) bool {
	path := providers.UpstreamRejectedField(err)
	if path == "" || sent == nil {
		return false
	}
	sentValue, inboundValue := jsonpath.GetBytes(sent, path), jsonpath.GetBytes(inbound, path)
	return sentValue.Exists() == inboundValue.Exists() && sentValue.Raw == inboundValue.Raw
}
