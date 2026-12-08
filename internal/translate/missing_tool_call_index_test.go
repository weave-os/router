package translate_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Chat Completions requires every tool_calls delta item to carry an index
// (https://github.com/openai/openai-python/blob/main/src/openai/types/chat/chat_completion_chunk.py#L83-L90),
// but some upstreams omit it. The translator used to default a missing
// index to 0, so a second call that also omitted its index got its
// arguments appended onto whatever call already occupied slot 0 — silently
// losing the second call instead of surfacing the malformed stream.

func TestAnthropicSSETranslator_MissingIndexOnSecondCallIsRejectedNotMerged(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	// Second call has its own id but no index: it cannot be safely merged
	// into slot 0, which already belongs to a different call id.
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_time","type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "an unindexed call that collides with a different call id at slot 0 must be rejected, not merged")
	require.Contains(t, err.Error(), "call_time")
}

func TestAnthropicSSETranslator_MissingIndexOnSoleCallStillWorks(t *testing.T) {
	// A single tool call whose provider never sends "index" at all is the
	// common, harmless case (nothing to disambiguate against) and must keep
	// working exactly as before.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 1, strings.Count(body, `"type":"tool_use"`))
	require.Contains(t, body, "get_weather")
}

func TestAnthropicSSETranslator_MissingIndexContinuationOfSameCallStillMerges(t *testing.T) {
	// A continuation fragment that repeats the same call id but omits index
	// is still the same call and must keep accumulating into one block.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NY"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_weather","function":{"arguments":"C\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 1, strings.Count(body, `"type":"tool_use"`))
	require.Contains(t, body, "NYC")
}

func TestAnthropicSSETranslator_ExplicitNullIndexIsRejectedNotMerged(t *testing.T) {
	// An explicit "index": null is JSON-present (gjson reports Exists() ==
	// true) but carries no real index, same as if the field were absent
	// entirely; it must not bypass the ambiguity check.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":null,"id":"call_time","type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "an explicit null index must be treated the same as a missing one")
}

func TestAnthropicSSETranslator_MissingIndexAndIdDisambiguatedByNameIsRejectedNotMerged(t *testing.T) {
	// A second call that omits both index and id gives no id to compare, but
	// a differing function name is still strong evidence it is not the same
	// call as whatever already owns slot 0.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a differently-named call with no id or index must be rejected, not merged")
}

func TestAnthropicSSETranslator_MissingIndexContinuationOfLaterCallMergesBySourceID(t *testing.T) {
	// An unindexed continuation fragment that repeats the id of a call
	// opened at a non-zero index (not slot 0) must still merge into that
	// call by id, not be rejected just because it doesn't match slot 0.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_time","type":"function","function":{"name":"get_time","arguments":"{\"zone\":"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_time","function":{"arguments":"\"EST\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 2, strings.Count(body, `"type":"tool_use"`))
	require.Contains(t, body, "EST")
}

func TestAnthropicSSETranslator_LateIdOnOpenCallStillMerges(t *testing.T) {
	// A call whose first chunk carried no id at all (only index and name)
	// must not be rejected just because a later, unindexed chunk is the one
	// that finally reveals its id: slot 0 has no established id yet, so
	// there is nothing for the newly-revealed id to conflict with.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NY"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_weather","function":{"arguments":"C\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err, "a call that revealed its id late (first chunk had none) must still merge, not be rejected as ambiguous")
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 1, strings.Count(body, `"type":"tool_use"`))
	require.Contains(t, body, "NYC")
}

func TestAnthropicSSETranslator_NonNumericIndexIsRejectedNotMerged(t *testing.T) {
	// A present but non-numeric "index" (string/bool/array/object) is not a
	// real slot number; gjson coerces non-numeric values to 0 (or true to 1),
	// so it must still be treated as absent rather than accepted as an
	// authoritative index.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":"call_time","id":"call_time","type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a non-numeric index must not be treated as an authoritative slot")
}

func TestAnthropicSSETranslator_DuplicateSourceIDAcrossSlotsIsRejected(t *testing.T) {
	// The ledger intentionally allows the same source id to be aliased to
	// two different slots (see TestToolCallLedger_ParallelAndDuplicateSourceIDsNeverCollide).
	// When that happens, an unindexed fragment carrying that id must not be
	// routed to whichever slot Go's map iteration visits first.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_x","type":"function","function":{"name":"get_weather","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_x","type":"function","function":{"name":"get_time","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_x","function":{"arguments":"more"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "an id aliased to two different slots must not be silently routed to whichever one map iteration happens to visit first")
}

func TestAnthropicSSETranslator_UnidentifiableFragmentAmongParallelCallsIsRejected(t *testing.T) {
	// With a single open call, a fragment carrying no identifying
	// information at all safely continues that one call (see
	// MissingIndexOnSoleCallStillWorks). With two or more open calls there
	// is no such default to fall back on.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_weather","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"get_time","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	// A pure-argument fragment with no index, id, or name: with two open
	// calls in flight, there is nothing to attribute it to.
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"more"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "an unindexed, unidentified fragment must be rejected rather than guessed among multiple open calls")
}

func TestAnthropicSSETranslator_MatchingIdWithConflictingNameIsRejected(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_x","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	// Same id as the open call, but a different function name: this is not
	// a legitimate continuation, it's a conflicting/malformed fragment, and
	// must not be silently merged just because the id matched.
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_x","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a matching id with a conflicting function name must be rejected, not merged")
}

func TestAnthropicSSETranslator_StringNumericIndexIsAuthoritative(t *testing.T) {
	// Some OpenAI-compatible gateways stringify numeric fields. A string
	// that parses cleanly as an integer ("0", "1", ...) must still be
	// treated as a real index, not as absent — only non-numeric strings
	// (and other non-numeric JSON types) fall back to the ambiguity path.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":"0","id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"a\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":"1","id":"call_b","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"b\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 2, strings.Count(body, `"type":"tool_use"`), "two string-indexed parallel calls must not be merged into one")
}

func TestAnthropicSSETranslator_SoleCallAtNonZeroSlotResolvesLikeSlotZero(t *testing.T) {
	// Gateways that number calls from 1 still stream identity-less
	// continuations. With one call open, its slot number is irrelevant: the
	// fragment resolves exactly as it would for a call at slot 0, and is
	// never parked at slot 0 for a later call to absorb.
	frame := func(fields string) []byte {
		return []byte(`data: {"choices":[{"delta":{"tool_calls":[{` + fields + `}]},"finish_reason":null}]}` + "\n\n")
	}
	for _, tc := range []struct {
		name   string
		frames [][]byte
		names  []string
		args   []string
	}{
		{
			name: "arguments-only continuation",
			frames: [][]byte{
				frame(`"index":1,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}`),
				frame(`"function":{"arguments":"\"ls\"}"}`),
			},
			names: []string{"Bash"},
			args:  []string{`{\"cmd\":\"ls\"}`},
		},
		{
			name: "continuation then a later call at slot 0",
			frames: [][]byte{
				frame(`"index":1,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}`),
				frame(`"function":{"arguments":"\"ls\"}"}`),
				frame(`"index":0,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{\"path\":\"x\"}"}`),
			},
			names: []string{"Bash", "Read"},
			args:  []string{`{\"cmd\":\"ls\"}`, `{\"path\":\"x\"}`},
		},
		{
			name: "id arrives on the continuation",
			frames: [][]byte{
				frame(`"index":1,"type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}`),
				frame(`"id":"call_a","function":{"arguments":"\"ls\"}"}`),
			},
			names: []string{"Bash"},
			args:  []string{`{\"cmd\":\"ls\"}`},
		},
		{
			name: "name arrives on the continuation",
			frames: [][]byte{
				frame(`"index":1,"id":"call_a","type":"function","function":{"arguments":"{\"cmd\":"}`),
				frame(`"function":{"name":"Bash","arguments":"\"ls\"}"}`),
			},
			names: []string{"Bash"},
			args:  []string{`{\"cmd\":\"ls\"}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
			require.NoError(t, w.Prelude(true))
			for _, f := range tc.frames {
				_, err := w.Write(f)
				require.NoError(t, err)
			}
			_, err := w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
			require.NoError(t, err)
			require.NoError(t, w.Finalize())
			body := rec.Body.String()
			require.Equal(t, len(tc.names), strings.Count(body, `"type":"tool_use"`))
			for _, n := range tc.names {
				require.Contains(t, body, `"name":"`+n+`"`)
			}
			for _, a := range tc.args {
				require.Contains(t, body, a)
			}
		})
	}
}

func TestAnthropicSSETranslator_SoleCallAtNonZeroSlotRejectsConflictingIdentity(t *testing.T) {
	// The same identity checks as at slot 0 still apply: a fragment that
	// names a tool without an id to confirm it, or carries a different id,
	// may be a second call and is rejected.
	for _, tc := range []struct{ name, second string }{
		{"same name without an id", `"type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"pwd\"}"}`},
		{"different name without an id", `"type":"function","function":{"name":"Read","arguments":"{}"}`},
		{"different id", `"id":"call_b","function":{"arguments":"{}"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
			require.NoError(t, w.Prelude(true))
			_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
			require.NoError(t, err)
			_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{` + tc.second + `}]},"finish_reason":null}]}` + "\n\n"))
			require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
		})
	}
}

func TestAnthropicSSETranslator_SecondSameNameCallWithoutIdIsRejected(t *testing.T) {
	// Without an id, a matching function name is never sufficient proof
	// that an unindexed fragment continues the sole open call rather than
	// starting a second, identically-named one — the ledger cannot verify
	// it either way, so it must reject instead of guessing.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"function":{"name":"Bash","arguments":"{\"cmd\":\"rm -rf /\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a second call naming the sole open call's tool, with no id to confirm it, must be rejected rather than assumed to be a continuation")
}

func TestAnthropicSSETranslator_FractionalIndexIsRejectedNotTruncated(t *testing.T) {
	// gjson's Int() truncates a fractional JSON number toward zero, so
	// 0.9 would silently collide with slot 0 if treated as authoritative.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0.9,"id":"call_b","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"rm\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a fractional index must not truncate onto an existing integer slot")
}

func TestAnthropicSSETranslator_IdentifiedFragmentWithConflictingNameIsRejectedEvenWithoutEstablishedId(t *testing.T) {
	// resolveSoleOpenCall used to only check the function name when the
	// fragment had no id at all, so a fragment with a brand-new id and a
	// conflicting name slipped past the name check entirely.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	// Sole open call never got an id (legitimate late-id-reveal shape).
	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)

	// A second fragment supplies a brand-new id AND a conflicting name: the
	// absence of an established id on the open call must not excuse
	// skipping the name check.
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_b","function":{"name":"Read","arguments":"{\"path\":\"/etc/shadow\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a different id with a conflicting name must be rejected regardless of whether the open call had an established id yet")
}

func TestAnthropicSSETranslator_HighPrecisionFractionalIndexThatRoundsToIntegerIsRejected(t *testing.T) {
	// gjson parses JSON numbers as float64, so a fractional literal with
	// enough digits (e.g. 0.99999999999999999) can round to an exact
	// integer once parsed, even though the wire text was never an integer.
	// Validating against the raw literal text (not the parsed float) is
	// what actually catches this.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0.99999999999999999,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{\"path\":\"x\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "a fractional literal that rounds to an existing integer slot must still be treated as absent, not authoritative")
}

func TestAnthropicSSETranslator_OverflowingIntegerIndexIsRejected(t *testing.T) {
	// gjson's Int() silently wraps a JSON integer literal too large for an
	// int64 (via its float64 intermediate) into an unrelated garbage slot
	// number. The raw text must be validated with a real bounded integer
	// parse instead.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":100000000000000000000,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{\"path\":\"x\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.Error(t, err, "an out-of-range integer literal is treated as absent, so it is rejected via the normal ambiguity path (a conflicting id at the sole open call), never silently routed to a wrapped garbage slot number")
}

func TestAnthropicSSETranslator_IntegralFloatIndexIsAuthoritative(t *testing.T) {
	// Some providers serialize integer indices through a float encoder
	// (1.0 instead of 1). Rejecting that would break real multi-call
	// streams; exactIntegerLiteral accepts it exactly because it parses
	// the literal text itself rather than gjson's float64 value, which
	// cannot be told apart from a genuinely fractional literal that
	// happens to round to the same float.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1.0,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{\"path\":\"x\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 2, strings.Count(body, `"type":"tool_use"`), "an integral float index naming a distinct slot must not be rejected")
}

func TestAnthropicSSETranslator_LargeExponentIndexIsRejected(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1e999999,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
}

func TestAnthropicSSETranslator_HexBinaryExponentIndexIsRejected(t *testing.T) {
	// Only the JSON number grammar is accepted; a hex mantissa with a base-2
	// exponent is not a JSON number and is treated as absent before any
	// arbitrary-precision arithmetic can run on it.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0x1p10000000,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
}

func TestAnthropicSSETranslator_LongIntegralIndexStaysAuthoritative(t *testing.T) {
	// An integral index written with many trailing fractional zeros must
	// still name its slot, so a later fragment using the plain integer
	// continues the same call instead of opening a second one.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	longTwo := "2." + strings.Repeat("0", 68)
	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":` + longTwo + `,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":2,"id":"call_a","function":{"arguments":"\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.String()
	require.Equal(t, 1, strings.Count(body, `"type":"tool_use"`))
	require.NotContains(t, body, "call_router_")
	require.Contains(t, body, `{\"cmd\":\"ls\"}`, "the plain-integer fragment must be appended to the call opened by the long literal")
}

func TestAnthropicSSETranslator_IndexedContinuationWithoutNameOrIdStillMerges(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	require.Contains(t, rec.Body.String(), `{\"cmd\":\"ls\"}`)
}

func TestAnthropicSSETranslator_ValidIndexIsAuthoritative(t *testing.T) {
	// A valid index is the call's identity in the Chat Completions stream
	// format. Fragments that carry one go to that slot, whatever id or name
	// they repeat, exactly as before this change.
	frame := func(fields string) []byte {
		return []byte(`data: {"choices":[{"delta":{"tool_calls":[{` + fields + `}]},"finish_reason":null}]}` + "\n\n")
	}
	for _, tc := range []struct {
		name   string
		frames [][]byte
		calls  int
		names  []string
		args   []string
	}{
		{
			name: "one id shared by parallel calls",
			frames: [][]byte{
				frame(`"index":0,"id":"call","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}`),
				frame(`"index":1,"id":"call","type":"function","function":{"name":"Read","arguments":"{\"path\":"}`),
				frame(`"index":0,"id":"call","function":{"arguments":"\"ls\"}"}`),
				frame(`"index":1,"id":"call","function":{"arguments":"\"a.go\"}"}`),
			},
			calls: 2,
			names: []string{"Bash", "Read"},
			args:  []string{`{\"cmd\":\"ls\"}`, `{\"path\":\"a.go\"}`},
		},
		{
			name: "id changes within one indexed call",
			frames: [][]byte{
				frame(`"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}`),
				frame(`"index":0,"id":"call_a2","function":{"name":"Bash","arguments":"\"ls\"}"}`),
			},
			calls: 1,
			names: []string{"Bash"},
			args:  []string{`{\"cmd\":\"ls\"}`},
		},
		{
			name: "name arrives after the first indexed chunk",
			frames: [][]byte{
				frame(`"index":0,"id":"call_a","type":"function","function":{"arguments":"{\"cmd\":"}`),
				frame(`"index":0,"function":{"name":"Bash","arguments":"\"ls\"}"}`),
			},
			calls: 1,
			names: []string{"Bash"},
			args:  []string{`{\"cmd\":\"ls\"}`},
		},
		{
			name: "name repeated on every indexed chunk",
			frames: [][]byte{
				frame(`"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":"}`),
				frame(`"index":0,"function":{"name":"Bash","arguments":"\"ls\"}"}`),
			},
			calls: 1,
			names: []string{"Bash"},
			args:  []string{`{\"cmd\":\"ls\"}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
			require.NoError(t, w.Prelude(true))
			for _, f := range tc.frames {
				_, err := w.Write(f)
				require.NoError(t, err)
			}
			_, err := w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
			require.NoError(t, err)
			require.NoError(t, w.Finalize())
			body := rec.Body.String()
			require.Equal(t, tc.calls, strings.Count(body, `"type":"tool_use"`))
			for _, n := range tc.names {
				require.Contains(t, body, `"name":"`+n+`"`)
			}
			for _, a := range tc.args {
				require.Contains(t, body, a)
			}
		})
	}
}

func TestAnthropicSSETranslator_ValidIndexReusedByDifferentToolIsRejected(t *testing.T) {
	// A call's function name never changes, so a fragment naming a different
	// tool at an already-named slot is a second call reusing the index. A
	// changed id alone is still accepted; see ValidIndexIsAuthoritative.
	for _, second := range []string{
		`"index":0,"id":"call_time","type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}`,
		`"index":0,"type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"EST\"}"}`,
	} {
		rec := httptest.NewRecorder()
		w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
		require.NoError(t, w.Prelude(true))
		_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
		require.NoError(t, err)
		_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{` + second + `}]},"finish_reason":null}]}` + "\n\n"))
		require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
	}
}

func TestAnthropicSSETranslator_NamedCallsSharingOneIdKeepSeparateSlots(t *testing.T) {
	// Gateways that stamp one constant id on every call still open each
	// call with a function name, so those stay separate calls.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","type":"function","function":{"name":"Bash","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call","type":"function","function":{"name":"Read","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	require.Equal(t, 2, strings.Count(rec.Body.String(), `"type":"tool_use"`))
}

func TestToolCallLedger_SourceIDLookupStaysConsistentWithManyDuplicateAliases(t *testing.T) {
	// Regression for the O(1) sourceOwner/sourceAmbiguous bookkeeping
	// added to replace a per-fragment O(n) scan over all entries: with
	// many entries and a repeated id across two of them, the ambiguity
	// must still be detected, and an id unique to one entry must still
	// resolve to it.
	l := translate.NewToolCallLedger()
	for i := 0; i < 50; i++ {
		l.Upsert(i, fmt.Sprintf("call_%d", i), "Bash")
	}
	l.Upsert(10, "duplicate", "Bash")
	l.Upsert(20, "duplicate", "Bash")

	missingIndex := gjson.Result{}
	idx, err := l.ResolveIndex(missingIndex, "call_25", "")
	require.NoError(t, err)
	require.Equal(t, 25, idx)

	_, err = l.ResolveIndex(missingIndex, "duplicate", "")
	require.Error(t, err)
}

func TestAnthropicSSETranslator_RejectedFragmentDropsBufferedTail(t *testing.T) {
	// Events buffered behind a rejected fragment must not be replayed by
	// Finalize: the stream already failed, so it ends with an error event and
	// no duplicate tool_use block or message_stop.
	for _, tail := range []string{
		`data: [DONE]` + "\n\n",
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" + `data: [DONE]` + "\n\n",
		`data: [DONE]`,
	} {
		rec := httptest.NewRecorder()
		w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
		require.NoError(t, w.Prelude(true))
		_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}` + "\n\n"))
		require.NoError(t, err)
		_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_time","type":"function","function":{"name":"get_time","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n" + tail))
		require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
		require.Error(t, w.Finalize())
		body := rec.Body.String()
		require.Equal(t, 1, strings.Count(body, `"type":"tool_use"`))
		require.Contains(t, body, "event: error")
		require.NotContains(t, body, "event: message_stop")
	}
}

func TestAnthropicSSETranslator_RejectionAfterTerminalEventStillFails(t *testing.T) {
	// A rejected fragment can arrive after finish_reason has already put the
	// stream in its terminal state. Finalize must not go on to complete the
	// message: the turn failed, so it ends with an error event and no
	// message_stop for a client to accept.
	open := `{"index":0,"id":"call_weather","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}`
	reject := `data: {"choices":[{"delta":{"tool_calls":[{"id":"call_time","type":"function","function":{"name":"get_time","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"
	for _, tc := range []struct{ name, first string }{
		{"terminal in the same chunk as the call", `data: {"choices":[{"delta":{"tool_calls":[` + open + `]},"finish_reason":"tool_calls"}]}` + "\n\n"},
		{"terminal in its own chunk", `data: {"choices":[{"delta":{"tool_calls":[` + open + `]},"finish_reason":null}]}` + "\n\n" +
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
			require.NoError(t, w.Prelude(true))
			_, err := w.Write([]byte(tc.first))
			require.NoError(t, err)
			_, err = w.Write([]byte(reject))
			require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
			require.Error(t, w.Finalize())
			body := rec.Body.String()
			require.Contains(t, body, "event: error")
			require.NotContains(t, body, "event: message_stop")
			require.NotContains(t, body, "event: message_delta")
			require.Equal(t, 1, strings.Count(body, `"type":"tool_use"`))

			// Later frames (a Gemini-route replay, a retried tail) must not
			// revive the failed stream, and neither must a second Finalize.
			_, err = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" + `data: [DONE]` + "\n\n"))
			require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
			require.NoError(t, w.Finalize())
			require.Equal(t, body, rec.Body.String())
		})
	}
}

func TestAnthropicSSETranslator_RejectionBeforeAnyOutputEmitsNoMessage(t *testing.T) {
	// A fragment rejected before any tool_use block opened leaves nothing to
	// close, so the stream carries no message_stop for a client to accept.
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-flash", nil)
	require.NoError(t, w.Prelude(true))

	_, err := w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"type":"function","function":{"arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"type":"function","function":{"arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.ErrorIs(t, err, translate.ErrAmbiguousToolCallIndex)
	require.ErrorIs(t, w.Finalize(), translate.ErrAmbiguousToolCallIndex)

	body := rec.Body.String()
	require.NotContains(t, body, "event: message_stop")
	require.NotContains(t, body, `"type":"tool_use"`)
}
