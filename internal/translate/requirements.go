package translate

import (
	"bytes"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/router"
)

func (e *RequestEnvelope) TranslationRequirements(endpoint router.TranslationEndpoint) router.TranslationRequirements {
	req := router.TranslationRequirements{
		Endpoint:      endpoint,
		FunctionTools: e.HasTools(),
		Images:        e.HasImages(),
	}
	switch e.format {
	case FormatAnthropic:
		body := e.structuralBody()
		req.SourceFormat = router.WireFormatAnthropic
		req.RestrictedToolCallers = anthropicRestrictedToolCallers(body)
		req.ReasoningReplay = jsonpath.GetBytes(body, "thinking").Exists() || hasContentType(body, "thinking")
		req.ReasoningSignature = jsonpath.GetBytes(body, "messages.#(content.#.signature!=\"\")").Exists()
		req.PromptCacheControl = containsKey(e.body, "cache_control")
		req.StructuredOutput = jsonpath.GetBytes(body, "output_config.format").Exists()
		req.Audio, req.Files = anthropicMediaRequirements(body)
		req.CitationsOrSearch = len(e.NativeServerTools()) > 0
	case FormatOpenAI:
		req.SourceFormat = router.WireFormatOpenAI
		req.ReasoningReplay = hasContentType(e.body, "reasoning") || jsonpath.GetBytes(e.body, "reasoning").Exists()
		req.StructuredOutput = jsonpath.GetBytes(e.body, "response_format").Exists()
		req.UsageDetail = jsonpath.GetBytes(e.body, "stream_options.include_usage").Bool()
		req.Audio, req.Files = openAIMediaRequirements(e.body)
		req.CitationsOrSearch = len(e.NativeServerTools()) > 0
	case FormatGemini:
		req.SourceFormat = router.WireFormatGemini
		req.GeminiCandidateCountRequiresNative = geminiCandidateCountRequiresNative(jsonpath.ParseBytes(e.body))
		req.NativeOnly = geminiReferencesCachedContent(jsonpath.ParseBytes(e.body))
		req.ReasoningSignature = containsKey(e.body, "thoughtSignature") || containsKey(e.body, "thought_signature")
		req.StructuredOutput = geminiStructuredOutput(e.body)
		req.CitationsOrSearch = len(e.NativeServerTools()) > 0
		req.Audio, req.Files = geminiMediaRequirements(e.body)
	case FormatOpenAIResponses:
	}
	return req
}

func geminiCandidateCountRequiresNative(root jsonpath.Result) bool {
	requiresNative := false
	root.ForEach(func(key, config jsonpath.Result) bool {
		if key.Str != "generationConfig" && key.Str != "generation_config" {
			return true
		}
		config.ForEach(func(key, count jsonpath.Result) bool {
			if key.Str == "candidateCount" || key.Str == "candidate_count" {
				requiresNative = count.Type != jsonpath.Number || !geminiJSONNumbersEqual(count.Raw, "1")
			}
			return !requiresNative
		})
		return !requiresNative
	})
	return requiresNative
}

func hasContentType(body []byte, typ string) bool {
	return jsonpath.GetBytes(body, "messages.#(content.#.type==\""+typ+"\")").Exists() ||
		jsonpath.GetBytes(body, "input.#(type==\""+typ+"\")").Exists()
}

func containsKey(body []byte, key string) bool {
	return bytes.Contains(body, []byte(`"`+key+`"`))
}

func containsAnyKey(body []byte, keys ...string) bool {
	for _, key := range keys {
		if containsKey(body, key) {
			return true
		}
	}
	return false
}

func anthropicMediaRequirements(body []byte) (audio, files bool) {
	jsonpath.BorrowBytes(body, "messages").ForEach(func(_, message jsonpath.Result) bool {
		message.Get("content").ForEach(func(_, block jsonpath.Result) bool {
			switch block.Get("type").String() {
			case "audio", "input_audio":
				audio = true
			case "document", "file", "input_file", "container_upload":
				files = true
			}
			return !audio || !files
		})
		return !audio || !files
	})
	return audio, files
}

const maxOpenAIMediaDepth = 8

func openAIMediaRequirements(body []byte) (audio, files bool) {
	visitOpenAIMedia(jsonpath.ParseBytes(body), 0, &audio, &files)
	return audio, files
}

func visitOpenAIMedia(value jsonpath.Result, depth int, audio, files *bool) {
	if depth > maxOpenAIMediaDepth {
		return
	}
	if value.IsObject() {
		typ := value.Get("type").String()
		switch typ {
		case "input_audio", "audio", "audio_url":
			*audio = true
		case "input_file", "file", "file_url":
			*files = true
		}
		value.ForEach(func(_, nested jsonpath.Result) bool {
			visitOpenAIMedia(nested, depth+1, audio, files)
			return !*audio || !*files
		})
		return
	}
	if value.IsArray() {
		value.ForEach(func(_, nested jsonpath.Result) bool {
			visitOpenAIMedia(nested, depth+1, audio, files)
			return !*audio || !*files
		})
	}
}

func geminiMediaRequirements(body []byte) (audio, files bool) {
	jsonpath.GetBytes(body, "contents").ForEach(func(_, content jsonpath.Result) bool {
		content.Get("parts").ForEach(func(_, part jsonpath.Result) bool {
			media := part.Get("inlineData")
			if !media.Exists() {
				media = part.Get("inline_data")
			}
			if !media.Exists() {
				media = part.Get("fileData")
			}
			if !media.Exists() {
				media = part.Get("file_data")
			}
			if !media.Exists() {
				return true
			}
			mimeType := strings.ToLower(media.Get("mimeType").String())
			if mimeType == "" {
				mimeType = strings.ToLower(media.Get("mime_type").String())
			}
			switch {
			case strings.HasPrefix(mimeType, "audio/"):
				audio = true
			case !strings.HasPrefix(mimeType, "image/") || !geminiMediaFetchable(media):
				files = true
			}
			return !audio || !files
		})
		return !audio || !files
	})
	return audio, files
}

func geminiReferencesCachedContent(root jsonpath.Result) bool {
	for _, field := range [...]string{"cachedContent", "cached_content"} {
		value := root.Get(field)
		if value.Type != jsonpath.Null && (value.Type != jsonpath.String || value.Str != "") {
			return true
		}
	}
	return false
}

func geminiStructuredOutput(body []byte) bool {
	config := geminiPartField(jsonpath.ParseBytes(body), "generationConfig", "generation_config")
	return geminiPartField(config, "responseSchema", "response_schema").Exists() ||
		geminiPartField(config, "responseJsonSchema", "response_json_schema").Exists() ||
		strings.EqualFold(geminiPartField(config, "responseMimeType", "response_mime_type").String(), "application/json")
}

func geminiMediaFetchable(media jsonpath.Result) bool {
	uri := media.Get("fileUri").String()
	if uri == "" {
		uri = media.Get("file_uri").String()
	}
	return uri == "" || strings.HasPrefix(uri, "https://") || strings.HasPrefix(uri, "http://")
}
