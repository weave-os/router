# JSON paths

`internal/jsonpath` reads and edits request, response and event JSON by path. It is the only package that imports [sonic](https://github.com/bytedance/sonic).

It returns what [gjson](https://github.com/tidwall/gjson) 1.18.0 and [sjson](https://github.com/tidwall/sjson) 1.2.5 return, byte for byte, including for malformed, truncated and duplicate-key documents. Clients and providers depend on those bytes, so treat a difference as a bug. `TestMatchesGJSONAndSJSON` compares the packages on generated documents.

## How it is fast

Most of a request body is inside long strings, and the router scans a body many times. The first 128 bytes of a string are scanned in Go. Past that, `skipString` asks sonic for the end of the string.

sonic 1.16.0 accepts some unterminated strings, for example a quote followed by 32 letters. `skipString` therefore keeps sonic's answer only when the byte there is a quote that is not escaped. Otherwise Go scans the string. `Valid` does not use sonic, because sonic accepts bad escapes and raw control characters.

No other sonic API is used: no nodes, no decoding, no generated code.

## Supported paths

| Syntax | Meaning |
| --- | --- |
| `a.b`, `items.0.name` | Members and array elements |
| `a\.b` | A member named `a.b`; use `Escape` for names that are not constants |
| `items.#` | Number of elements |
| `items.#.name` | The member of every element that has it, as an array |
| `items.#(type=="text")` | First element that matches; `==`, `!=` or a bare path for existence |
| `items.-1` | When editing: append, or delete the last element |
| `:0` | When editing: the member named `0`, never an index |

Wildcards, modifiers (`@reverse`), `[a,b]` and `{a,b}` selections, `!literals`, the other comparison operators and `#(...)#` are not supported. `TestJSONPathsUseSupportedSyntax` fails when a constant path uses them.

`..` and, inside an array, `|` also work as in gjson, because tool-argument repair builds paths from client member names and these two get through its escaping. Do not write them on purpose. That repair escapes every other special character, so a new path built from client names must do the same.

Two deliberate differences from sjson, both errors instead of an edit:

- An edit that would pad an array with more than 16,777,216 `null` elements. sjson allocates them until memory runs out. No request is known to reach this since tool-argument repair started matching member names exactly. Never call real sjson with a large index, not even in a test.
- An edit through a `#` path, such as `messages.#(role=="user").content`. Find the element first and edit it by index.

## Memory

`GetBytes` and `ParseBytes` copy what they return, so a result never keeps the body alive or changes with it. `Get` and `Parse` return views of the string they were given. Results can be read from several goroutines.

Race builds use the Go scanner instead of sonic, because the race detector cannot see reads made by assembly.

`memory.go` holds the only `unsafe` code: views between `string` and `[]byte`.

## Upgrading Go or sonic

sonic's fast path is built for amd64 and arm64 up to Go 1.27. On a newer Go release or another architecture, `skip_portable.go` replaces it: results are the same and large requests are slower. After sonic supports the new release, raise its version and both build tags together.

sonic links to Go runtime internals, so a Go upgrade can also fail at link time or at startup. For either upgrade:

```bash
JSONPATH_DIFFERENTIAL_CASES=5000000 go test -run TestMatches -timeout 60m ./internal/jsonpath
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/router
```
