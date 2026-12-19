package proxy

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/translate"
)

func responsesChatCompletionsBodyClass() ingress.DispatchErrorClass {
	return ingress.DispatchErrorClass{
		Kind:       ingress.DispatchErrorResponsesChatCompletionsBody,
		Status:     http.StatusBadRequest,
		Message:    "Unsupported parameter: 'messages'. In the Responses API, this parameter has moved to 'input'. Try again with the new parameter, or POST this body to /v1/chat/completions.",
		LogLevel:   "warn",
		LogMessage: "Rejected request: Chat Completions body posted to /v1/responses",
	}
}

func classifyResponsesUnsupportedInput(err error) (ingress.DispatchErrorClass, bool) {
	var unsupported *ResponsesUnsupportedInputError
	if !errors.As(err, &unsupported) {
		return ingress.DispatchErrorClass{}, false
	}
	return ingress.DispatchErrorClass{
		Kind:          ingress.DispatchErrorUnsupportedResponsesInput,
		Status:        http.StatusBadRequest,
		Message:       unsupported.ClientMessage(),
		NoClientRetry: true,
		LogLevel:      "warn",
		LogMessage:    "Responses request contains input items that require a native OpenAI Responses model",
	}, true
}

type ResponsesUnsupportedInputError struct {
	Err   error
	Items []string
}

func (e *ResponsesUnsupportedInputError) Error() string {
	return e.ClientMessage()
}

func (e *ResponsesUnsupportedInputError) Unwrap() error {
	return e.Err
}

func (e *ResponsesUnsupportedInputError) ClientMessage() string {
	return fmt.Sprintf("Unsupported Responses input item(s): %s. These items require a native OpenAI Responses model.", strings.Join(e.Items, ", "))
}

func wrapResponsesUnsupportedInputError(err error, nativeOnly bool, report []translate.ResponseTransform, body []byte) error {
	if !nativeOnly || !isResponsesNativeEligibilityError(err) {
		return err
	}
	items := unsupportedResponsesInputItems(report, body)
	if len(items) == 0 {
		return err
	}
	return &ResponsesUnsupportedInputError{Err: err, Items: items}
}

func isResponsesNativeEligibilityError(err error) bool {
	if policy.IsRequestLimitRejection(err) {
		return false
	}
	return errors.Is(err, policy.ErrNoRoutableModels) ||
		errors.Is(err, policy.ErrNoEligibleArm) ||
		errors.Is(err, ErrTranslationCompatibleProviderUnavailable) ||
		errors.Is(err, router.ErrAllowlistEmptiesPool)
}

func unsupportedResponsesInputItems(report []translate.ResponseTransform, body []byte) []string {
	items := make([]string, 0, min(len(report), ingress.NativeOnlyReasonLimit))
	seen := make(map[string]struct{}, len(report))
	for _, transform := range report {
		if transform.Action != "preserved" || !isResponsesInputNativeOnlyCode(transform.Code) {
			continue
		}
		if len(items) == ingress.NativeOnlyReasonLimit {
			break
		}
		label := formatUnsupportedResponsesInputItem(transform.Path, body)
		if _, exists := seen[label]; exists {
			continue
		}
		seen[label] = struct{}{}
		items = append(items, label)
	}
	return items
}

func isResponsesInputNativeOnlyCode(code string) bool {
	switch code {
	case "responses_unknown_input_native_only",
		"responses_message_content_native_only",
		"responses_message_role_native_only",
		"responses_reasoning_native_only",
		"responses_reasoning_summary_native_only",
		"responses_reasoning_content_native_only",
		"responses_reasoning_unknown_native_only",
		"responses_reasoning_replay_native_only":
		return true
	default:
		return false
	}
}

func formatUnsupportedResponsesInputItem(path string, body []byte) string {
	itemType := gjson.GetBytes(body, path+".type").String()
	if itemType == "" {
		if dot := strings.LastIndex(path, "."); dot > 0 {
			itemType = gjson.GetBytes(body, path[:dot]+".type").String()
		}
	}
	if itemType != "" && path != "" {
		return itemType + " at " + path
	}
	if itemType != "" {
		return itemType
	}
	return path
}
