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
	text := toolResultContentGJSON(content)
	isError := block.Get("is_error").Bool()
	if nested {
		images := geminiToolResultImages(content, geminiFunctionResponseImageTypes)
		if len(images) == 0 {
			return geminiFunctionResponsePart(name, text, isError), nil
		}
		return geminiFunctionResponseWithImages(name, text, isError, images), nil
	}
	var parts []string
	for _, img := range geminiToolResultImages(content, geminiInlineImageTypes) {
		parts = append(parts, geminiTextPart("Image returned by tool "+name+":"), geminiInlineDataPart(img.mime, img.data))
	}
	return geminiFunctionResponsePart(name, text, isError), parts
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

func geminiToolResultImages(content gjson.Result, accepted map[string]bool) []geminiImage {
	if content.Type != gjson.JSON || !content.IsArray() {
		return nil
	}
	var images []geminiImage
	content.ForEach(func(_, inner gjson.Result) bool {
		if inner.Get("type").String() != "image" || inner.Get("source.type").String() != "base64" {
			return true
		}
		data := inner.Get("source.data").String()
		mime := inner.Get("source.media_type").String()
		if mime == "" {
			mime = "image/jpeg"
		}
		if data != "" && accepted[mime] {
			images = append(images, geminiImage{mime: mime, data: data})
		}
		return true
	})
	return images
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
