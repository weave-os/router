## Why

<!-- What problem does this solve? Link the issue (e.g., Closes #1234). -->

## Change

<!-- Summarize what changed and what intentionally stays unchanged. -->

Placement: `<layer>/<package>`, because `<reason>`.

## Verification

<!-- Describe regression tests (failing before, passing after, and negative controls) and list commands run. -->

- [ ] Commits follow Conventional Commits and include DCO sign-off (`git commit -s`)
- [ ] No customer/org names, private identifiers, or secrets in code, tests, commits, or PR text
- [ ] Layering and architecture checks pass (`go test ./internal/architecture/...`, `make arch-ratchet`, `make inference-boundary`, `make check-changed`)
- [ ] If touching `internal/proxy`, `internal/translate`, `internal/providers`, `internal/router/catalog`, or `cmd/router`: verified smoke suite (`make smoke`) or confirmed no cassette refresh needed
- [ ] If this is a `refactor:` / `structural` PR: all golden files remain byte-identical