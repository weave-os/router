package translate

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"testing"

	"weave-os/router/internal/requestcontext"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func noisyImageBlock(t *testing.T) string {
	t.Helper()
	src := image.NewPaletted(image.Rect(0, 0, 8001, 100), color.Palette{color.Black, color.White})
	_, err := rand.NewChaCha8([32]byte{}).Read(src.Pix)
	require.NoError(t, err)
	for i := range src.Pix {
		src.Pix[i] &= 1
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, src))
	return buildAnthropicImageBlock("data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()))
}

func TestFitAnthropicImagesUsesLaterSavings(t *testing.T) {
	first := noisyImageBlock(t)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8001, 1))))
	second := buildAnthropicImageBlock("data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()))
	second = second[:len(second)-2] + string(bytes.Repeat([]byte(" "), 4_000_000)) + "}}"
	body := []byte(`{"messages":[{"role":"user","content":[` + first + "," + second + `]}]}`)
	body = append(body, bytes.Repeat([]byte(" "), requestcontext.MaxRequestBodyBytes-len(body))...)
	fitted := fitAnthropicImages(body)
	require.Less(t, len(fitted), len(body))
	source := gjson.GetBytes(fitted, "messages.0.content.0.source")
	require.Equal(t, "image/png", source.Get("media_type").Str)
	require.Greater(t, len(source.Raw), len(first))
}

func TestFitAnthropicImagesSharesRemainingBytesAcrossCopies(t *testing.T) {
	block := noisyImageBlock(t)
	body := []byte(`{"messages":[{"role":"user","content":[` + block + "," + block + `]}]}`)
	body = append(body, bytes.Repeat([]byte(" "), requestcontext.MaxRequestBodyBytes-len(body)-100_000)...)
	fitted := fitAnthropicImages(body)
	require.LessOrEqual(t, len(fitted), requestcontext.MaxRequestBodyBytes)
	content := gjson.GetBytes(fitted, "messages.0.content").Array()
	require.Len(t, content, 2)
	require.Equal(t, "image/jpeg", content[0].Get("source.media_type").Str)
	require.Equal(t, content[0].Raw, content[1].Raw)
}
