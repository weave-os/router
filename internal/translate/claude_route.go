package translate

import "weave-os/router/internal/jsonpath"

const (
	minRouteScanBytes   = 256 << 10
	minToolPayloadBytes = 8 << 10
)

type claudeRouteShape struct {
	structuralBody    []byte
	originals         map[int]jsonpath.Result
	omittedImageBytes int
}

func ParseClaudeCodeRoute(body []byte) (*RequestEnvelope, error) {
	env, err := ParseAnthropic(body)
	if err != nil || len(body) < minRouteScanBytes {
		return env, err
	}

	messages := jsonpath.Get(string(body), "messages")
	if !messages.IsArray() {
		return env, nil
	}
	shape := claudeRouteShape{originals: make(map[int]jsonpath.Result)}
	start := 0
	messages.ForEach(func(index, message jsonpath.Result) bool {
		if len(message.Raw) < minToolPayloadBytes || message.Get("role").String() != "user" {
			return true
		}
		visitToolPayloads(message.Get("content"), func(value jsonpath.Result, image bool) {
			if value.Type != jsonpath.String || len(value.Raw) < minToolPayloadBytes {
				return
			}
			shape.originals[int(index.Int())] = message
			if image {
				shape.omittedImageBytes += jsonStringBytes(value)
			}
			shape.structuralBody = append(shape.structuralBody, body[start:value.Index]...)
			shape.structuralBody = append(shape.structuralBody, '"', '"')
			start = value.Index + len(value.Raw)
		})
		return true
	})
	if start > 0 {
		shape.structuralBody = append(shape.structuralBody, body[start:]...)
		env.routeShape = &shape
	}
	return env, nil
}

func visitToolPayloads(content jsonpath.Result, visit func(value jsonpath.Result, image bool)) {
	if !content.IsArray() {
		return
	}
	content.ForEach(func(_, block jsonpath.Result) bool {
		if block.Get("type").String() != "tool_result" {
			return true
		}
		result := block.Get("content")
		if !result.IsArray() {
			visit(result, false)
			return true
		}
		result.ForEach(func(_, part jsonpath.Result) bool {
			switch part.Get("type").String() {
			case "text":
				visit(part.Get("text"), false)
			case "image":
				visit(part.Get("source.data"), true)
			}
			return true
		})
		return true
	})
}

func (e *RequestEnvelope) structuralBody() []byte {
	if e.routeShape != nil {
		return e.routeShape.structuralBody
	}
	return e.body
}

func (e *RequestEnvelope) originalMessage(index int, message jsonpath.Result) jsonpath.Result {
	if e.routeShape != nil {
		if original, ok := e.routeShape.originals[index]; ok {
			return original
		}
	}
	return message
}
