package translate_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func screenshotPNG(t *testing.T, width, height int) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height))))
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestAnthropicGIFFramePlacement(t *testing.T) {
	palette := color.Palette{color.White, color.Black}
	frame := image.NewPaletted(image.Rect(4000, 100, 4100, 200), palette)
	var encoded bytes.Buffer
	require.NoError(t, gif.EncodeAll(&encoded, &gif.GIF{
		Image:  []*image.Paletted{frame},
		Delay:  []int{0},
		Config: image.Config{ColorModel: palette, Width: 10000, Height: 300},
	}))
	body := fmt.Appendf(nil, `{"model":"claude-opus-5-5","max_tokens":1024,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/gif","data":"%s"}}]}]}`, base64.StdEncoding.EncodeToString(encoded.Bytes()))
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(nil, translate.EmitOptions{TargetProvider: providers.ProviderAnthropic, TargetModel: "claude-opus-5-5"})
	require.NoError(t, err)
	data := gjson.GetBytes(prep.Body, "messages.0.content.0.source.data").Str
	result, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 8000, 240), result.Bounds())
	require.Equal(t, color.RGBA{255, 255, 255, 255}, color.RGBAModel.Convert(result.At(3240, 120)))
	require.Equal(t, color.RGBA{}, color.RGBAModel.Convert(result.At(100, 120)))
}

func TestAnthropicImageDecodeBudget(t *testing.T) {
	// Two distinct truncated GIFs with 10,000 x 4,000 logical screens.
	header := "GIF89a\x10\x27\xa0\x0f\x00\x00\x00"
	first := base64.StdEncoding.EncodeToString([]byte(header))
	second := base64.StdEncoding.EncodeToString([]byte(header + "\x00"))
	original := screenshotPNG(t, 8001, 1)
	for _, tc := range []struct {
		name, next   string
		wantOriginal bool
	}{
		{"duplicate charged once", first, false},
		{"distinct failures exhaust budget", second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const block = `{"type":"image","source":{"type":"base64","media_type":"image/gif","data":"%s"}},`
			body := fmt.Appendf(nil, `{"model":"claude-opus-5-5","max_tokens":1024,"messages":[{"role":"user","content":[`+block+block+`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}]}]}`, first, tc.next, original)
			env, err := translate.ParseAnthropic(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(nil, translate.EmitOptions{TargetProvider: providers.ProviderAnthropic, TargetModel: "claude-opus-5-5"})
			require.NoError(t, err)
			require.Equal(t, tc.wantOriginal, bytes.Contains(prep.Body, []byte(original)))
		})
	}
}

func TestAnthropicImageCountBudget(t *testing.T) {
	original := screenshotPNG(t, 3001, 1)
	inline := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + original + `"}}`
	remote := `{"type":"image","source":{"type":"url","url":"https://example.org/shot.png"}},`
	body := fmt.Appendf(nil, `{"model":"claude-opus-5-5","max_tokens":1024,"messages":[{"role":"user","content":[%s%s]}]}`, strings.Repeat(remote, 600), inline)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(nil, translate.EmitOptions{TargetProvider: providers.ProviderAnthropic, TargetModel: "claude-opus-5-5"})
	require.NoError(t, err)
	require.True(t, bytes.Contains(prep.Body, []byte(original)))
}

func TestCodexScreenshotHistoryAnthropic(t *testing.T) {
	wide := screenshotPNG(t, 3600, 1200)
	small := screenshotPNG(t, 24, 24)
	for _, count := range []int{20, 21} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			body := fmt.Appendf(nil, `{"model":"gpt-5.5","input":[
 {"type":"message","role":"user","content":[{"type":"input_text","text":"Check the layout"}]},
 {"type":"function_call","call_id":"call_1","name":"view_image","arguments":"{}"},
 {"type":"function_call_output","call_id":"call_1","output":[{"type":"input_image","image_url":"data:image/png;base64,%s","detail":"original"}]},
 {"type":"message","role":"user","content":[%s{"type":"input_text","text":"Compare"}]}]}`, wide, strings.Repeat(`{"type":"input_image","image_url":"data:image/png;base64,`+small+`"},`, count-1))
			converted, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: true})
			require.NoError(t, err)
			env, err := translate.ParseOpenAI(converted.Body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(nil, translate.EmitOptions{TargetModel: "claude-opus-5-5", TargetProvider: providers.ProviderAnthropic})
			require.NoError(t, err)
			require.Equal(t, count, bytes.Count(prep.Body, []byte(`"type":"image"`)))
			require.Equal(t, count-1, bytes.Count(prep.Body, []byte(small)))
			if count == 20 {
				require.Contains(t, string(prep.Body), wide)
				return
			}
			for _, msg := range gjson.GetBytes(prep.Body, "messages").Array() {
				for _, part := range msg.Get("content").Array() {
					if data := part.Get("source.data").Str; data != "" && data != small {
						cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
						require.NoError(t, err)
						require.Equal(t, 3000, cfg.Width)
						require.Equal(t, 1000, cfg.Height)
						return
					}
				}
			}
			t.Fatal("missing tool screenshot")
		})
	}
}

// https://platform.claude.com/docs/en/build-with-claude/vision#request-limits
func TestAnthropicImageLimits(t *testing.T) {
	const remote = `{"type":"image","source":{"type":"url","url":"https://example.org/shot.png"}}`
	for _, tc := range []struct {
		name                            string
		height, remoteCount, wantHeight int
	}{
		{"normal boundary", 8000, 0, 8000},
		{"normal oversized", 8001, 0, 8000},
		{"many boundary", 3000, 19, 3000},
		{"many oversized", 3001, 19, 3000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := screenshotPNG(t, 1, tc.height)
			block := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + original + `"}}`
			body := fmt.Appendf(nil, `{"model":"claude-opus-5-5","max_tokens":1024,"messages":[
 {"role":"user","content":"Check the page"},
 {"role":"assistant","content":[{"type":"tool_use","name":"browser","id":"toolu_1","input":{}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[%s]},%s%s]}]}`, block, strings.Repeat(remote+",", tc.remoteCount), block)
			env, err := translate.ParseAnthropic(body)
			require.NoError(t, err)
			opts := translate.EmitOptions{TargetProvider: providers.ProviderAnthropic, TargetModel: "claude-opus-5-5"}
			prep, err := env.PrepareAnthropic(nil, opts)
			require.NoError(t, err)
			require.True(t, gjson.ValidBytes(prep.Body))
			content := gjson.GetBytes(prep.Body, "messages.2.content").Array()
			require.Len(t, content, tc.remoteCount+2)
			for _, item := range content[1 : len(content)-1] {
				require.JSONEq(t, remote, item.Raw)
			}
			data := content[0].Get("content.0.source.data").Str
			require.Equal(t, data, content[len(content)-1].Get("source.data").Str)
			if tc.height == tc.wantHeight {
				require.Equal(t, original, data)
				return
			}
			cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
			require.NoError(t, err)
			require.Equal(t, tc.wantHeight, cfg.Height)
			require.Equal(t, 1, cfg.Width)
			opts.TargetProvider = providers.ProviderWaferAnthropic
			other, err := env.PrepareAnthropic(nil, opts)
			require.NoError(t, err)
			require.Equal(t, 2, bytes.Count(other.Body, []byte(original)))
		})
	}
}
