package translate

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/router"
)

func openAICompatRejectedKeys(body []byte, opts EmitOptions) []string {
	var rejectedKeys []string
	if opts.Capabilities.Supports(router.CapReasoning) {
		for _, key := range []string{"presence_penalty", "frequency_penalty"} {
			if jsonpath.GetBytes(body, key).Exists() {
				rejectedKeys = append(rejectedKeys, key)
			}
		}
	}
	if opts.Capabilities.Supports(router.CapRejectsStopSequences) && jsonpath.GetBytes(body, "stop").Exists() {
		rejectedKeys = append(rejectedKeys, "stop")
	}
	return rejectedKeys
}
