# Request envelope ownership

`ParseOpenAI`, `ParseAnthropic`, and `ParseGemini` retain the supplied JSON
buffer to avoid copying an entire request. After a successful parse, treat
that buffer as read-only for the lifetime of the envelope. If a caller must
reuse or modify its input buffer, pass `bytes.Clone(body)` to the parser.
Treat emitted body bytes as read-only too: a passthrough can return the
original buffer.

Use `Clone` for independently editable envelopes. In-package mutations must
use `replaceBody` with a new buffer; replacing the body also discards its
cached token statistics. Concurrent reads are supported; do not mutate an
envelope while another goroutine is reading it.
