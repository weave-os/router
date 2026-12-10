package translate

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBatchedMetadataPreservesWireBytes(t *testing.T) {
	body := bytes.Replace(estimateFixture(500<<10), []byte(`"messages":`), []byte(`"messages" :   `), 1)
	original := bytes.Clone(body)
	for _, ov := range []EmitOverrides{
		{Model: "replacement", FloorMaxTokensValue: 64, ForceOutputConfigEffort: "low", StripOutputConfigFormat: true, DeleteKeys: []string{"extra"}},
		{Model: "before", DeleteKeys: []string{"absent", "nested.absent"}},
		{Model: "after", DeleteKeys: []string{"messages.0.content.0.text"}},
		{Model: "after", DeleteKeys: []string{"messages"}},
	} {
		want, err := editMetadata(body, ov)
		require.NoError(t, err)
		got, err := applyOverrides(body, ov)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Equal(t, original, body)
	}
}

func TestEstimatesFollowCloneMutation(t *testing.T) {
	original, err := ParseAnthropic(estimateFixture(100))
	require.NoError(t, err)
	before := original.FullTokenEstimate()
	clone := original.Clone()
	require.NoError(t, clone.AppendClientCompactionInstruction(strings.Repeat("x", 512)))
	fresh, err := ParseAnthropic(clone.body)
	require.NoError(t, err)
	require.Greater(t, clone.FullTokenEstimate(), before)
	require.Equal(t, fresh.FullTokenEstimate(), clone.FullTokenEstimate())
	require.Equal(t, fresh.ContextOverflowTokenEstimate(), clone.ContextOverflowTokenEstimate())
	require.Equal(t, before, original.FullTokenEstimate())
}

func estimateFixture(size int) []byte {
	return []byte(`{"model":"before","max_tokens":8,"output_config":{"format":{},"keep":true},"messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("x", size) + `"}]}],"extra":1}`)
}

func BenchmarkHotPathRequestTranslationEnvelope(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{{"small", 64}, {"500KiB", 500 << 10}} {
		b.Run(tc.name, func(b *testing.B) {
			body := estimateFixture(tc.size)
			ov := EmitOverrides{Model: "after", FloorMaxTokensValue: 64, ForceOutputConfigEffort: "high", StripOutputConfigFormat: true, DeleteKeys: []string{"extra"}}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				e, err := ParseAnthropic(body)
				if err != nil {
					b.Fatal(err)
				}
				_ = e.FullTokenEstimate()
				_ = e.ContextOverflowTokenEstimate()
				_ = e.SignatureTokenSavings()
				if _, err = e.emitSameFormat(ov); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
