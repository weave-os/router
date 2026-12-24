package translate

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"weave-os/router/internal/requestcontext"

	"github.com/tidwall/gjson"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func buildAnthropicImageBlock(urlStr string) string {
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("type")
	jw.Str("image")
	jw.Key("source")
	jw.Obj()
	if mime, data, ok := parseDataURL(urlStr); ok {
		jw.Key("type")
		jw.Str("base64")
		jw.Key("media_type")
		jw.Str(mime)
		jw.Key("data")
		jw.Str(data)
	} else {
		jw.Key("type")
		jw.Str("url")
		jw.Key("url")
		jw.Str(urlStr)
	}
	jw.EndObj()
	jw.EndObj()
	return string(jw.Bytes())
}

func fitAnthropicImages(body []byte) []byte {
	if !bytes.Contains(body, []byte(`"image"`)) {
		return body
	}
	const maxImages = 600
	var sources []gjson.Result
	forEachAnthropicImage(body, func(block gjson.Result) {
		if len(sources) <= maxImages {
			sources = append(sources, block.Get("source"))
		}
	})
	if len(sources) > maxImages {
		return body
	}
	limit := 8000
	if len(sources) > 20 {
		limit = 3000
	}

	var out []byte
	offset := 0
	remainingPixels := 80_000_000
	replacements := make(map[string][]byte)
	for _, source := range sources {
		if source.Get("type").Str != "base64" {
			continue
		}
		data := source.Get("data").Str
		replacement, seen := replacements[data]
		if !seen {
			replacement = resizedAnthropicSource(data, limit, &remainingPixels)
			replacements[data] = replacement
		}
		if replacement == nil {
			continue
		}
		end := source.Index + len(source.Raw)
		if len(out)+(source.Index-offset)+len(replacement)+len(body[end:]) > requestcontext.MaxRequestBodyBytes {
			return body
		}
		out = append(out, body[offset:source.Index]...)
		out = append(out, replacement...)
		offset = end
	}
	if offset == 0 {
		return body
	}
	return append(out, body[offset:]...)
}

func resizedAnthropicSource(data string, limit int, remainingPixels *int) []byte {
	resized, mediaType := resizeAnthropicImage(data, limit, remainingPixels)
	if resized == nil {
		return nil
	}
	var out []byte
	out = append(out, `{"type":"base64","media_type":"`+mediaType+`","data":"`...)
	out = base64.StdEncoding.AppendEncode(out, resized)
	return append(out, `"}`...)
}

func resizeAnthropicImage(data string, limit int, remainingPixels *int) ([]byte, string) {
	cfg, format, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	longest := max(cfg.Width, cfg.Height)
	const maxPixels = 40_000_000
	if err != nil || longest <= limit || cfg.Height <= 0 || cfg.Width <= 0 || cfg.Width > min(maxPixels, *remainingPixels)/cfg.Height {
		return nil, ""
	}
	*remainingPixels -= cfg.Width * cfg.Height
	src, _, err := image.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err != nil {
		return nil, ""
	}
	scale := func(side int) int { return max(1, (side*limit+longest/2)/longest) }
	dst := image.NewRGBA(image.Rect(0, 0, scale(cfg.Width), scale(cfg.Height)))
	frame := src.Bounds()
	origin := image.Pt(frame.Min.X*limit/longest, frame.Min.Y*limit/longest)
	target := image.Rect(0, 0, scale(frame.Dx()), scale(frame.Dy())).Add(origin)
	draw.ApproxBiLinear.Scale(dst, target, src, frame, draw.Src, nil)

	const maxEncodedBytes = 10_000_000
	var buf bytes.Buffer
	if format != "jpeg" {
		if err := png.Encode(&buf, dst); err == nil && base64.StdEncoding.EncodedLen(buf.Len()) <= maxEncodedBytes {
			return buf.Bytes(), "image/png"
		}
	}
	for _, quality := range []int{90, 75, 55} {
		buf.Reset()
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err == nil && base64.StdEncoding.EncodedLen(buf.Len()) <= maxEncodedBytes {
			return buf.Bytes(), "image/jpeg"
		}
	}
	return nil, ""
}
