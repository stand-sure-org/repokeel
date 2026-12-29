# Contributing to repokeel

Thank you for your interest in contributing to `repokeel`!

## Prerequisites

- **Go 1.26.9+** (includes stdlib `os.Root` security fixes)
- **git**
- **gh** (GitHub CLI) — required for live GitHub governance/PR commands (mocked in unit tests)
- **gitleaks** — required by the embedded global secret-scanning hook
- **shellcheck** & **python3** — for linting embedded hook templates

## Local Development

```sh
make vet          # go vet ./...
make test         # go test -race -count=1 ./...
make build        # builds ./repokeel
```

### macOS results without waiting for a hosted runner

`scripts/test-macos.sh <pr-number>` runs vet and the tests on your Mac, against the pull request's exact head commit in a temporary worktree. Add `--post` to record the result on that commit as the `macos-local` status. It refuses pull requests from forks, because their code would run with your account's access. It adds to the hosted macOS check and doesn't replace it.

## Coding & Testing Guidelines

- Format all Go code with `gofmt`.
- **Hermetic unit tests**: Never require live GitHub network access or mutate the host developer's `~/.config/git/hooks` in tests. Use `t.TempDir()` and `internal/execx.FakeRunner`.
- **Security invariants**:
  - Never pass user-controlled strings to `sh -c`.
  - Validate GitHub identifiers (`ghclient.ValidateIdent` / `ValidateOwnerRepo` / `ValidateSHA`) and use `--` before positional refs/endpoints.
  - Preserve `os.OpenRoot` / `os.Lstat` symlink confinement for filesystem writers.
  - Keep mutating commands (`fix`, `init`) dry-run by default and single-repo scoped.
- Run `shellcheck` on any modified Bash hook templates in `internal/hooks/templates/` and verify Python hook templates remain Python 3.9+ compatible (`from __future__ import annotations`).

## Submitting a Pull Request

1. Fork the repository and create a topic branch from `main`.
2. Add or update unit tests covering your change.
3. Ensure `go vet ./...` and `go test -race -count=1 ./...` pass.
4. Open a pull request against `main` with a clear summary and test plan.

## License

By contributing to `repokeel`, you agree that your contributions will be licensed under the [Apache License 2.0](./LICENSE).
