## Build and verification

- Run tasks with `mise run <task>`.
- Do not call pinned tools such as `go` or `golangci-lint` directly.
- Run `mise run check` before handing off changes.
- Keep formatting, dependency updates, and generation in their separate write-mode tasks such as `mise run fmt` and `mise run tidy`.
- Follow this sequence when updating a tool:
  1. Bump it with `mise upgrade --bump <tool>`.
  2. Run `mise lock` and `mise run check`.
  3. Commit `mise.toml`, `mise.lock`, and `.mise/locks/` together.


## Product contracts

- Follow the supported platforms and safety properties in [README.md](README.md).
- Treat command help as the canonical documentation of user-facing contracts.
- Keep the README a landing page.
- Keep command help and the README consistent with observable behavior.


## End-to-end tests

- Run the CLI workflows with `mise run e2e`. To test another executable, run `ESHEEP_E2E_BINARY=/path/to/esheep mise run e2e`.
- Exercise the public CLI. Use synthetic session files and independently specified answers. Never commit personal transcripts.
- Add or extend a workflow for new user-facing capabilities and fixes to user-visible regressions.
- Preserve expectations during refactors, optimizations, dependency updates, and rewrites. Change them only for an intentional product change or a demonstrably incorrect expectation. Explain the reason in the PR. If the intended behavior is unclear, ask before changing it.
- Review snapshot diffs individually and edit the expected text by hand. Never weaken assertions, drop coverage, or refresh snapshots just to make a failing test pass.


## Breaking changes

- Use clean-break mode for every breaking change until this instruction is removed from this file.
- Old forms may remain only in Git history and change records.
- Do not add compatibility guards, aliases, migration errors, tests, comments, or documentation that retain old forms.
