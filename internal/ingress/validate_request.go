package ingress

import (
	"errors"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

var ErrInvalidClientRequest = errors.New("invalid client request")

type InvalidRequestError struct {
	Field  string
	Reason string
	cause  error
}

func (err *InvalidRequestError) Error() string { return err.Field + ": " + err.Reason }

func (err *InvalidRequestError) Unwrap() error {
	if err.cause != nil {
		return err.cause
	}
	return ErrInvalidClientRequest
}

func ValidateMessagesRequest(body []byte) error {
	return validateMessagesRequest(body, "max_tokens")
}

func ValidateChatCompletionsRequest(body []byte) error {
	return validateMessagesRequest(body, "max_tokens", "max_completion_tokens")
}

func validateMessagesRequest(body []byte, tokenFields ...string) error {
	root, err := requestObject(body)
	if err != nil {
		return err
	}
	if !nonEmptyArray(root.Get("messages")) {
		return &InvalidRequestError{Field: "messages", Reason: "must be a non-empty array"}
	}
	return validateTokenFields(root, tokenFields...)
}

func ValidateResponsesRequest(body []byte) error {
	root, err := requestObject(body)
	if err != nil {
		return err
	}
	input := root.Get("input")
	if root.Get("messages").Exists() && !input.Exists() {
		return nil
	}
	if err := validateResponsesInput(input, root.Get("previous_response_id").Exists()); err != nil {
		return err
	}
	return validateTokenFields(root, "max_output_tokens")
}

func validateResponsesInput(input gjson.Result, continuation bool) error {
	if continuation {
		if !input.Exists() || input.IsArray() || input.Type == gjson.String {
			return nil
		}
		return &InvalidRequestError{Field: "input", Reason: "must be a string or array"}
	}
	if (input.Type == gjson.String && input.Str != "") || nonEmptyArray(input) {
		return nil
	}
	return &InvalidRequestError{Field: "input", Reason: "must be a non-empty string or array"}
}

func nonEmptyArray(value gjson.Result) bool {
	return value.IsArray() && value.Get("0").Exists()
}

func requestObject(body []byte) (gjson.Result, error) {
	if gjson.ValidBytes(body) {
		if root := gjson.ParseBytes(body); root.IsObject() {
			return root, nil
		}
	}
	return gjson.Result{}, &InvalidRequestError{Field: "body", Reason: "must be a JSON object", cause: ErrRequestNotJSONObject}
}

func validateTokenFields(root gjson.Result, fields ...string) error {
	for _, field := range fields {
		value := root.Get(field)
		if value.Type == gjson.Null {
			continue
		}
		if value.Type != gjson.Number || !positiveInt64(value.Raw) {
			return &InvalidRequestError{Field: field, Reason: "must be a positive integer that fits in int64"}
		}
	}
	return nil
}

func positiveInt64(number string) bool {
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(number), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" || strings.HasPrefix(digits, "-") {
		return false
	}
	scale := -int64(len(fraction))
	if hasExponent {
		power, err := strconv.ParseInt(exponent, 10, 64)
		if err != nil || power < -int64(len(number)) || power > int64(len(number))+19 {
			return false
		}
		scale += power
	}
	significant := strings.TrimRight(digits, "0")
	scale += int64(len(digits) - len(significant))
	if scale < 0 || int64(len(significant))+scale > 19 {
		return false
	}
	value, err := strconv.ParseInt(significant+strings.Repeat("0", int(scale)), 10, 64)
	return err == nil && value > 0
}
