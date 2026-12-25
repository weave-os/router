package ingress

import (
	"context"
	"fmt"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

type Responses struct{}

func (Responses) DispatchBodies(body []byte, terminalResponses bool) (nativeBody, conversionBody []byte, err error) {
	nativeBody, err = translate.StripRouterReasoningFromResponsesInput(body)
	if err != nil {
		return nil, nil, err
	}
	if !terminalResponses {
		return nativeBody, body, nil
	}
	preVisualNative, err := stripResponsesNonVisualTerminalArtifacts(nativeBody)
	if err != nil {
		return nil, nil, err
	}
	conversionBody, err = stripResponsesVisualArtifacts(body)
	if err != nil {
		return nil, nil, err
	}
	if sameByteSlice(preVisualNative, body) {
		return conversionBody, conversionBody, nil
	}
	nativeBody, err = stripResponsesVisualArtifacts(preVisualNative)
	if err != nil {
		return nil, nil, err
	}
	return nativeBody, conversionBody, nil
}

func (Responses) ConvertCodexResponses(ctx context.Context, body []byte, portableCodex bool, shouldRescue func(conversion translate.ResponsesConversion) bool) (translate.ResponsesConversion, error) {
	conversion, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: portableCodex})
	if err == nil && requestcontext.ClientIdentityFrom(ctx).ClientApp == requestcontext.ClientAppDevinDesktop {
		err = conversion.NormalizeDevinForceModelSkill()
	}
	if err != nil || !portableCodex || !conversion.Requirements.NativeOnly {
		return conversion, err
	}
	readableRepliesOnly := onlyReadableAgentRepliesNativeOnly(conversion.Report)
	if !readableRepliesOnly && !shouldRescue(conversion) {
		return conversion, nil
	}
	rescued, _ := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: true, LossyRescue: true})
	if len(rescued.Body) == 0 || rescued.Requirements.NativeOnly {
		return conversion, nil
	}
	observability.FromContext(ctx).Info("Converting native-only Codex history lossily for translated providers",
		"native_only_reasons", NativeOnlyReasons(conversion.Report, body), "readable_agent_replies_only", readableRepliesOnly)
	return rescued, nil
}

func onlyReadableAgentRepliesNativeOnly(report []translate.ResponseTransform) bool {
	for _, transform := range report {
		if transform.Action == "preserved" && transform.Code != translate.ReadableAgentReplyPayloadNativeOnly {
			return false
		}
	}
	return true
}

func stripResponsesVisualArtifacts(body []byte) ([]byte, error) {
	stripped, err := translate.StripCommandOutcomesFromResponsesInput(body)
	if err != nil {
		return nil, fmt.Errorf("strip Responses command outcome: %w", err)
	}
	stripped, err = translate.StripRoutingBadgeFromResponsesInput(stripped)
	if err != nil {
		return nil, fmt.Errorf("strip native Responses routing badge: %w", err)
	}
	stripped, err = translate.StripFeedbackFooterFromResponsesInput(stripped)
	if err != nil {
		return nil, fmt.Errorf("strip native Responses feedback footer: %w", err)
	}
	return stripped, nil
}

func stripResponsesNonVisualTerminalArtifacts(body []byte) ([]byte, error) {
	stripped, err := translate.StripRouterCommandsFromResponsesInput(body)
	if err != nil {
		return nil, fmt.Errorf("strip Responses router command: %w", err)
	}
	return translate.StripHistoricalCommandsFromResponsesInput(stripped)
}

func sameByteSlice(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}
