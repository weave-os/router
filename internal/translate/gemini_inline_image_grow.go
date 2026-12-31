package translate

import "strings"

func geminiOpenAIInlineImagePart(mime, base64Data string) string {
	pw := newJSONWriter()
	pw.Obj()
	pw.Key("inlineData")
	pw.Obj()
	pw.Key("mimeType")
	pw.Str(mime)
	pw.Key("data")
	if len(base64Data) >= 8<<10 {
		escapedLineBreakOverhead := 5 * (strings.Count(base64Data, "\r") + strings.Count(base64Data, "\n"))
		pw.buf.Grow(pw.bw.Buffered() + len(base64Data) + escapedLineBreakOverhead + len(`""}}`))
	}
	pw.Str(base64Data)
	pw.EndObj()
	pw.EndObj()
	return string(pw.Bytes())
}
