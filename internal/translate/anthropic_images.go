package translate

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/tidwall/gjson"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func fitAnthropicImages(body []byte) []byte {
	if !bytes.Contains(body, []byte(`"image"`)) {
		return body
	}
	var sources []gjson.Result
	forEachAnthropicImage(body, func(block gjson.Result) {
		sources = append(sources, block.Get("source"))
	})
	limit := 8000
	if len(sources) > 20 {
		limit = 3000
	}

	var out []byte
	offset := 0
	for _, source := range sources {
		if source.Get("type").Str != "base64" {
			continue
		}
		resized, media := resizeAnthropicImage(source.Get("data").Str, limit)
		if resized == nil {
			continue
		}
		out = append(out, body[offset:source.Index]...)
		out = append(out, `{"type":"base64","media_type":"`+media+`","data":"`...)
		out = base64.StdEncoding.AppendEncode(out, resized)
		out = append(out, `"}`...)
		offset = source.Index + len(source.Raw)
	}
	if offset == 0 {
		return body
	}
	return append(out, body[offset:]...)
}

func resizeAnthropicImage(data string, limit int) ([]byte, string) {
	cfg, format, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	longest := max(cfg.Width, cfg.Height)
	const maxPixels = 40_000_000
	if err != nil || longest <= limit || cfg.Height <= 0 || cfg.Width <= 0 || cfg.Width > maxPixels/cfg.Height {
		return nil, ""
	}
	src, _, err := image.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err != nil {
		return nil, ""
	}
	scale := func(side int) int { return max(1, (side*limit+longest/2)/longest) }
	dst := image.NewRGBA(image.Rect(0, 0, scale(cfg.Width), scale(cfg.Height)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)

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
