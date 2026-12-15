package translate

import "github.com/tidwall/gjson"

var geminiInlineImageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true, "image/heic": true, "image/heif": true,
}

var geminiFunctionResponseImageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true,
}

type geminiImage struct {
	mime string
	data string
}

func geminiInlineDataPart(mime, data string) string {
	jw := newJSONWriter()
	jw.Obj()
	writeGeminiInlineData(jw, mime, data)
	jw.EndObj()
	return string(jw.Bytes())
}

func writeGeminiInlineData(jw *jsonWriter, mime, data string) {
	jw.Key("inlineData")
	jw.Obj()
	jw.Key("mimeType")
	jw.Str(mime)
	jw.Key("data")
	jw.Str(data)
	jw.EndObj()
}

func geminiToolResultParts(name string, block gjson.Result, nested bool) (string, []string) {
	content := block.Get("content")
	isError := block.Get("is_error").Bool()
	if nested {
		images, skipped := geminiToolResultImages(content, geminiFunctionResponseImageTypes)
		text := withSkippedImageNotes(toolResultContentGJSON(content), skipped)
		if len(images) == 0 {
			return geminiFunctionResponsePart(name, text, isError), nil
		}
		return geminiFunctionResponseWithImages(name, text, isError, images), nil
	}
	images, skipped := geminiToolResultImages(content, geminiInlineImageTypes)
	label := geminiToolImageLabel(name, block.Get("tool_use_id").String())
	var parts []string
	for _, img := range images {
		parts = append(parts, geminiTextPart(label), geminiInlineDataPart(img.mime, img.data))
	}
	return geminiFunctionResponsePart(name, withSkippedImageNotes(toolResultContentGJSON(content), skipped), isError), parts
}

func geminiToolImageLabel(name, callID string) string {
	if callID == "" {
		return "Image returned by tool " + name + ":"
	}
	return "Image returned by tool " + name + " (call " + callID + "):"
}

func withSkippedImageNotes(text string, skipped []string) string {
	for _, mime := range skipped {
		if text != "" {
			text += "\n"
		}
		text += "[" + mime + " image omitted: Gemini does not accept this image type]"
	}
	return text
}

func geminiFunctionResponseWithImages(name, text string, isError bool, images []geminiImage) string {
	key := geminiFunctionResponseResult
	if isError {
		key = geminiFunctionResponseError
	}
	pw := newJSONWriter()
	pw.Obj()
	pw.Key("functionResponse")
	pw.Obj()
	pw.Key("name")
	pw.Str(name)
	pw.Key("response")
	pw.Obj()
	pw.Key(key)
	pw.Str(text)
	pw.EndObj()
	pw.Key("parts")
	pw.Arr()
	for _, img := range images {
		pw.Obj()
		writeGeminiInlineData(pw, img.mime, img.data)
		pw.EndObj()
	}
	pw.EndArr()
	pw.EndObj()
	pw.EndObj()
	return string(pw.Bytes())
}

func geminiToolResultImages(content gjson.Result, accepted map[string]bool) ([]geminiImage, []string) {
	if content.Type != gjson.JSON || !content.IsArray() {
		return nil, nil
	}
	var images []geminiImage
	var skipped []string
	content.ForEach(func(_, inner gjson.Result) bool {
		if inner.Get("type").String() != "image" || inner.Get("source.type").String() != "base64" {
			return true
		}
		data := inner.Get("source.data").String()
		mime := inner.Get("source.media_type").String()
		if mime == "" {
			mime = "image/jpeg"
		}
		switch {
		case data == "":
		case accepted[mime]:
			images = append(images, geminiImage{mime: mime, data: data})
		default:
			skipped = append(skipped, mime)
		}
		return true
	})
	return images, skipped
}

func insertGeminiParts(parts []string, at int, inserted []string) []string {
	if len(inserted) == 0 {
		return parts
	}
	out := make([]string, 0, len(parts)+len(inserted))
	out = append(out, parts[:at]...)
	out = append(out, inserted...)
	return append(out, parts[at:]...)
}
