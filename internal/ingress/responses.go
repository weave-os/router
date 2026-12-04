package ingress

import (
	"context"
	"fmt"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/translate"
)

type Responses struct{}

func (Responses) DispatchBodies(body []byte, terminalResponses, codexClient bool) (nativeBody, conversionBody []byte, plaintextCollaboration bool, err error) {
	nativeBody, err = translate.StripRouterReasoningFromResponsesInput(body)
	if err != nil {
		return nil, nil, false, err
	}
	if codexClient {
		nativeBody, plaintextCollaboration, err = translate.StripCollaborationEncryptionMarkers(nativeBody)
		if err != nil {
			return nil, nil, false, fmt.Errorf("strip collaboration encryption markers: %w", err)
		}
	}
	if !terminalResponses {
		return nativeBody, body, plaintextCollaboration, nil
	}
	nativeBody, err = stripResponsesTerminalArtifacts(nativeBody)
	if err != nil {
		return nil, nil, false, err
	}
	conversionBody, err = stripResponsesVisualArtifacts(body)
	if err != nil {
		return nil, nil, false, err
	}
	return nativeBody, conversionBody, plaintextCollaboration, nil
}

func (Responses) ConvertCodexResponses(ctx context.Context, body []byte, portableCodex bool, shouldRescue func(conversion translate.ResponsesConversion) bool) (translate.ResponsesConversion, error) {
	conversion, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: portableCodex})
	if err != nil || !portableCodex || !conversion.Requirements.NativeOnly || !shouldRescue(conversion) {
		return conversion, err
	}
	rescued, _ := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: true, LossyRescue: true})
	if len(rescued.Body) == 0 || rescued.Requirements.NativeOnly {
		return conversion, nil
	}
	observability.FromContext(ctx).Info("Converting native-only Codex history lossily for a turn the Responses wire family cannot serve",
		"native_only_reasons", NativeOnlyReasons(conversion.Report, body))
	return rescued, nil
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

func stripResponsesTerminalArtifacts(body []byte) ([]byte, error) {
	stripped, err := translate.StripRouterCommandsFromResponsesInput(body)
	if err != nil {
		return nil, fmt.Errorf("strip Responses router command: %w", err)
	}
	stripped, err = translate.StripHistoricalCommandsFromResponsesInput(stripped)
	if err != nil {
		return nil, err
	}
	return stripResponsesVisualArtifacts(stripped)
}
