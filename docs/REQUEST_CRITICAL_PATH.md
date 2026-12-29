# Request critical path

Every traced inference request reports where its wall-clock time went. The numbers
are attributes on the existing HTTP server span, so they follow the APM trace
(`WV_APM_OTLP_ENDPOINT`, OTLP over gRPC). They are not on the reporting spans
(`router.decision`, `router.upstream`) and measure waiting, not CPU use.

`/v1/messages`, `/v1/chat/completions`, `/v1/responses`, the Gemini routes,
`/v1/route/handoff` and `/v1/route/preview` report them. `/v1/route`, `count_tokens`,
image and model-list routes do not. Without a recording span nothing is measured.

## Attributes

All names start with `router.critical_path.`. Durations are integer nanoseconds.
Every attribute is present whenever `version` is, unless its row says otherwise.

| Attribute | Meaning |
| --- | --- |
| `version` | Contract version, currently `1`. |
| `total_ns` | From the first route middleware to the handler's return. |
| `pre_dispatch_ns` | From the same start to just before the first provider request. Equals `total_ns` when `dispatched` is false. |
| `dispatched` | Whether any provider request for the client's turn started. |
| `first_output_ns` | From the same start until Router reads the first provider event with text or a tool call. This is not when the client receives it. Only server-sent event streams are scanned, and an event over 64 KiB is skipped. Absent when none was seen, never `0`. |
| `first_output_observed` | Whether `first_output_ns` is present. |
| `<window>_unattributed_ns` | Time that no stage covers. |
| `<window>_coarse_ns` | Time that only `preparation` covers. |
| `<window>.stage.<stage>_ns` | Time the stage was active. Absent when the stage never ran. In `pre_dispatch`, `0` means it ran only after dispatch. |
| `dropped_intervals` | Measurements lost to the 128-interval limit. Above `0`, unattributed time is overstated. |

`<window>` is `total` or `pre_dispatch`.

| Stage | Covers |
| --- | --- |
| `auth`, `admission`, `billing` | Credential checks, serving and classifier-thread admission, and balance and spend gates. |
| `preparation` | From the handler's start to the first dispatch. Broad by design. |
| `request_read` | Receiving the request body. This includes the client's upload time, so a high value is not always Router's cost. |
| `request_parsing` | Validating, parsing and cleaning the request body. |
| `request_analysis` | Deriving what routing needs from the body: features, token estimates, session identity and Router commands. |
| `selection` | The whole routing decision, including any classification or helper call inside it. |
| `classification`, `classifier_rpc` | Classifier-thread work with its store and lock, and the classifier request as Router sees it. |
| `helper_inference` | Handover and pre-compaction summaries. They never count as the first dispatch. |
| `credentials` | Provider eligibility, funding authorization and subscription leases, including token refresh. |
| `translation` | Choosing the provider request format and building the request. |
| `transport` | From a provider request to its response headers, for each attempt. |
| `await_output`, `streaming` | From headers to first output, then to the end of the stream. |
| `upstream_body` | From headers to the end when no output was recognized, such as errors and non-streaming responses. |
| `retry_wait`, `settlement` | Retry and throttle sleeps, and the synchronous debit. |
| `bookkeeping` | Router's own records that the request waits for: session state, inference attempts and the first-prompt claim. It also counts inside `selection` when routing reads them. |

## Reading the numbers

- Compute coverage for each request, then aggregate:
  `1 - (pre_dispatch_unattributed_ns + pre_dispatch_coarse_ns) / pre_dispatch_ns`.
  The target is at least 95%. Counting `coarse` as unexplained stops the broad
  `preparation` stage from hiding a gap.
- Never add stages together. They overlap, and concurrent work counts in each one.
  Unattributed and coarse time are measured on the merged timeline, so overlap never
  counts twice there.
- Never subtract one percentile from another.
- Treat an absent attribute as missing, not as zero.
- Reasoning, pings, role-only events and Router notices are not first output.
- `classifier_rpc` includes network time and retries. Current classifier responses
  carry no server-side timing, so queueing and inference cannot be separated.
- `latency.preupstream_ms` on `router.upstream` still ends at a helper call when one
  runs first. Prefer `pre_dispatch_ns`.

## Collecting spans

- An inbound `traceparent` is continued, so callers can join on trace ID. Each request
  has one HTTP server span, and every request is sampled.
- Spans are exported every 5 seconds through a 2,048-span queue. A full queue drops
  spans silently, so raise `OTEL_BSP_MAX_QUEUE_SIZE` for load tests.
- After `SIGTERM`, Router drains requests for up to 6 seconds, then allows 1.5 seconds
  to flush. A request that outlives the drain may have no span.

Attribute names come from a fixed list. No prompt, credential, model, user or session
value is recorded here.

## Checks

```bash
go test ./internal/timing ./internal/dispatch ./internal/providers/httputil -run 'CriticalPath|HelperInference|TracingLeaves|ObserveOutput|UpstreamAttempt'
go test ./internal/server -run MessagesRoute
go test ./internal/observability/apm -run CriticalPathExport
go test ./internal/timing -run '^$' -bench CriticalPath -benchmem
```
