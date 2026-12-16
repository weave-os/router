package translate

import "github.com/tidwall/gjson"

func requireNativeForPreviousResponse(conversion ResponsesConversion, err error) (ResponsesConversion, error) {
	if err != nil {
		return conversion, err
	}
	previous := gjson.GetBytes(conversion.OriginalBody, "previous_response_id")
	if previous.Type != gjson.String || previous.Str == "" {
		return conversion, nil
	}
	conversion.Requirements.NativeOnly = true
	conversion.Report = append(conversion.Report, ResponseTransform{Code: "responses_previous_response_native_only", Action: "preserved", Path: "previous_response_id"})
	return conversion, nil
}
