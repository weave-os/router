package ingress

import (
	"context"
	"fmt"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

type Responses struct{}

func (Responses) DispatchBodies(ctx context.Context, body []byte, clientApp string) (nativeBody, conversionBody []byte, err error) {
	stage := timing.PathFrom(ctx).Start(timing.RequestParsing)
	defer stage.End()
	nativeBody, err = translate.StripRouterReasoningFromResponsesInput(body)
	if err != nil {
		return nil, nil, err
	}
	if !requestcontext.SupportsResponsesTerminalSurfaces(clientApp) {
		return nativeBody, body, nil
	}
	nativeBody, err = stripResponsesTerminalArtifacts(nativeBody, clientApp == requestcontext.ClientAppCodex)
	if err != nil {
		return nil, nil, err
	}
	conversionBody, err = stripResponsesVisualArtifacts(body)
	if err != nil {
		return nil, nil, err
	}
	return nativeBody, conversionBody, nil
}

func (Responses) ConvertCodexResponses(ctx context.Context, body []byte, portableCodex bool, shouldRescue func(conversion translate.ResponsesConversion) bool) (translate.ResponsesConversion, error) {
	stage := timing.PathFrom(ctx).Start(timing.Translation)
	defer stage.End()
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

func stripResponsesTerminalArtifacts(body []byte, codex bool) ([]byte, error) {
	stripped, err := translate.StripRouterCommandsFromResponsesInput(body)
	if err != nil {
		return nil, fmt.Errorf("strip Responses router command: %w", err)
	}
	stripped, err = translate.StripHistoricalCommandsFromResponsesInput(stripped, codex)
	if err != nil {
		return nil, err
	}
	return stripResponsesVisualArtifacts(stripped)
}
