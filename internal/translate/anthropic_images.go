package translate

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/requestcontext"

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
	if len(body) > requestcontext.MaxRequestBodyBytes || !bytes.Contains(body, []byte(`"image"`)) {
		return body
	}
	const maxImages = 600
	var sources []jsonpath.Result
	forEachAnthropicImage(body, func(block jsonpath.Result) {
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

	groups := make(map[string]*anthropicImageGroup)
	var ordered []*anthropicImageGroup
	for _, source := range sources {
		if source.Get("type").Str != "base64" {
			continue
		}
		data := source.Get("data").Str
		group := groups[data]
		if group == nil {
			group = &anthropicImageGroup{data: data}
			groups[data] = group
			ordered = append(ordered, group)
		}
		group.count++
		group.originalBytes += len(source.Raw)
	}
	size := planAnthropicImages(ordered, limit, len(body))
	var out []byte
	offset := 0
	for _, source := range sources {
		if source.Get("type").Str != "base64" {
			continue
		}
		replacement := groups[source.Get("data").Str].replacement
		if replacement == nil {
			continue
		}
		if out == nil {
			out = make([]byte, 0, size)
		}
		out = append(out, body[offset:source.Index]...)
		out = append(out, replacement...)
		offset = source.Index + len(source.Raw)
	}
	if offset == 0 {
		return body
	}
	return append(out, body[offset:]...)
}

type anthropicImageGroup struct {
	data                   string
	count, originalBytes   int
	replacement, preferred []byte
}

func planAnthropicImages(groups []*anthropicImageGroup, limit, bodyBytes int) int {
	remainingPixels := 180_000_000
	preferredBytes := requestcontext.MaxRequestBodyBytes
	for _, group := range groups {
		dst, format := resizeAnthropicImage(group.data, limit, &remainingPixels)
		if dst == nil {
			continue
		}
		budget := (requestcontext.MaxRequestBodyBytes - bodyBytes + group.originalBytes) / group.count
		group.encode(dst, format, budget, preferredBytes)
		preferredBytes -= len(group.preferred)
		if group.replacement != nil {
			bodyBytes += len(group.replacement)*group.count - group.originalBytes
		}
	}
	for _, group := range groups {
		if group.preferred == nil {
			continue
		}
		current := group.originalBytes
		if group.replacement != nil {
			current = len(group.replacement) * group.count
		}
		next := bodyBytes - current + len(group.preferred)*group.count
		if next <= requestcontext.MaxRequestBodyBytes {
			group.replacement = group.preferred
			bodyBytes = next
		}
	}
	return bodyBytes
}

func (group *anthropicImageGroup) encode(dst *image.RGBA, format string, budget, preferredBytes int) {
	const maxEncodedBytes = 10_000_000
	if format != "jpeg" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err == nil && base64.StdEncoding.EncodedLen(buf.Len()) <= maxEncodedBytes {
			group.preferred = anthropicBase64Source(buf.Bytes(), "image/png")
		}
	}
	if group.preferred == nil {
		group.preferred = fitAnthropicJPEG(dst, maxEncodedBytes)
	}
	if len(group.preferred) <= budget {
		group.replacement = group.preferred
		group.preferred = nil
		return
	}
	if len(group.preferred)*group.count > preferredBytes {
		group.preferred = nil
	}
	const overhead = len(`{"type":"base64","media_type":"image/jpeg","data":""}`)
	group.replacement = fitAnthropicJPEG(dst, budget-overhead)
}

func anthropicBase64Source(resized []byte, mediaType string) []byte {
	var out []byte
	out = append(out, `{"type":"base64","media_type":"`+mediaType+`","data":"`...)
	out = base64.StdEncoding.AppendEncode(out, resized)
	return append(out, `"}`...)
}

func resizeAnthropicImage(data string, limit int, remainingPixels *int) (*image.RGBA, string) {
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
	return dst, format
}

func fitAnthropicJPEG(dst *image.RGBA, maxEncodedBytes int) []byte {
	var buf bytes.Buffer
	for _, quality := range []int{90, 75, 55} {
		buf.Reset()
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err == nil && base64.StdEncoding.EncodedLen(buf.Len()) <= maxEncodedBytes {
			return anthropicBase64Source(buf.Bytes(), "image/jpeg")
		}
	}
	for dst.Rect.Dx() > 1 || dst.Rect.Dy() > 1 {
		smaller := image.NewRGBA(image.Rect(0, 0, max(1, dst.Rect.Dx()/2), max(1, dst.Rect.Dy()/2)))
		draw.ApproxBiLinear.Scale(smaller, smaller.Bounds(), dst, dst.Bounds(), draw.Src, nil)
		dst = smaller
		buf.Reset()
		if err := jpeg.Encode(&buf, dst, nil); err == nil && base64.StdEncoding.EncodedLen(buf.Len()) <= maxEncodedBytes {
			return anthropicBase64Source(buf.Bytes(), "image/jpeg")
		}
	}
	return nil
}
