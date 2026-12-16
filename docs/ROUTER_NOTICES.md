# Router notices

`translate.RouterNotice` carries router provenance, a unique identity, a typed
kind, display text, a served model and an optional attempt identity. Proxy policy
owns wording and suppression. `NoticeDelivery` and `NewProtocolNoticeSink` own
serialization and client-wire presentation, below provider conversion.

| Client format | Presentation | Non-streaming |
| --- | --- | --- |
| Anthropic Messages | Leading text content block | Suppressed |
| OpenAI Responses | Assistant output item with replay provenance | Prefix on assistant text |
| OpenAI Chat Completions | Leading assistant content chunk | Suppressed |
| Gemini | Leading model text part | Suppressed |

All sinks use existing protocol encoders. Native and converted streams reach the
same sink. Gemini ingress normally serves native Gemini. Antigravity requests can
also use a converted upstream path unless the request requires native Gemini, as
with explicit cached context. Unknown formats and hidden presentation suppress
notices. Unknown harnesses receive only standard protocol text, never private SSE
event names.

A notice can be delivered before provider headers. `NoticeCapabilities.Eager`
commits its prelude while holding the serialization lock, when the client writer
supports `CommitPrelude`. Existing Anthropic and Gemini model-choice notices keep
their buffered placement; Chat and Responses keep eager delivery. This choice
belongs to request composition, independently of a notice's kind.

The delivery owner buffers fragmented SSE records and serializes provider writes
with notice writes. It suppresses additional notices after provider content starts
or a terminal record arrives. A producer must stop on cancellation or a delivery
error; a disconnect remains latched. Header configuration happens before concurrent
streaming writes.

`ResetAttempt(true)` discards an abandoned partial record while retaining visible
notice identities and protocol continuation. `ResetAttempt(false)` also resets
buffered notice encoding, for an attempt whose prelude was never visible. The
proxy's provider-commit buffer remains the retry gate. Notice bytes do not feed
provider output-progress callbacks, timing, usage, empty-completion validation or
attempt success accounting. Existing error renderers terminate a committed stream
in its client-native format.

Responses notices retain their item IDs, output indexes and text in terminal
snapshots, including multiple notices during a retry. Sequence and output-index
rewriting happens in the Responses encoder. Converted provider summaries are
collected above this sink, so router text never contributes to them.

Replay recognition lives in `notice_content.go`. Legacy branded markers retain
their wording. Other notice prose carries an invisible router-owned prefix. The
Messages, Responses and Gemini ingress cleaners share these recognition rules;
provider thinking, signatures, tools and usage stay outside notice cleanup.

Terminal Responses clients replay provenance-marked model announcements. Their
last replayed selection controls same-model notice suppression, independently of
the server's completed-turn history. An eager notice may already be visible when
a request resumes before its predecessor completes; a sibling agent sharing a
legacy session key must not change which model this client has seen. Selection
history is read before cleanup and is never forwarded to providers as context.

`NoticeModelSelection` and `NoticeFundingWarning` share the delivery API and
sinks. Funding policy stays in proxy, using the billing reason and subscription
family to select the existing copy and once-per-conversation replay key. Messages
retains Anthropic attribution; Chat and Responses retain ChatGPT attribution.
A funding warning replaces the model-selection notice when eligible. Linked-first
funding carries no warning, and terminal-surface opt-outs suppress either kind.

The subscription bypass uses the same buffered Messages boundary. Abandoned
partial provider records and their pending warning are discarded before routed
recovery. A committed provider response cannot recover onto a second stream.
Upstream terminal observation and usage extraction sit above synthetic delivery,
so a warning cannot turn an empty or truncated provider response into success.
Client statusline/title helpers remain separate lifecycle integrations.

Slow-start notices measure dispatch to first provider content, including earlier
attempts when a rescue occurred, but excluding client tool execution before the
request. Subagent turns suppress them, including automatically routed children
and their tool continuations, so a child cannot consume the parent's cooldown.
Codex continuations also suppress a notice already replayed since the last user
prompt, independently of worker restarts and the five-minute process cooldown.
This replay rule requires the notice in the supplied history; concurrent requests
or histories omitting it still rely on the process cooldown.
Identified Codex clients can also send native exec/poll timing headers
or a code-mode `Script completed` / `Wall time … seconds` header. The notice shows
that last result's reported call duration separately when its call ID and tool
identity match; it never adds tool time to provider wait. A result saying
`Process running with session ID` is labeled as a yielded call, not the underlying
process's total runtime or a claim that it is still running at notice time.
Missing or unrecognized headers remain unknown. This is not a session-wide tool
duration: the observed Codex payload has no per-tool start/end timestamps,
parallel results are not summed, and nested tool stdout is not a timing source.

## Validation evidence

Synthetic localhost checks on October 20, 2026 used Claude Code 2.1.294 with
Anthropic Messages SSE and Codex CLI 0.160.0 with Responses SSE. Both clients
accepted initial and corrected notices, suppressed notices, provider thinking,
tool calls followed by a tool-result request, and client-native errors after an
early notice. Claude's structured stream exposed the notice and provider text;
its plain print mode returned the final answer block. Codex exposed both notice
and answer items, plus native Responses reasoning. Claude retried the synthetic
server error before reporting it; Codex reported a failed turn.

These checks used generated synthetic wire output without provider calls. They
verify CLI parsing and output, not the full interactive screen or statusline.
Policy and protocol tests separately cover opt-outs, same-model suppression,
replay cleanup, retry continuation, provider-progress exclusion, concurrent
writes, cancellation, disconnects, and terminal output consistency.
