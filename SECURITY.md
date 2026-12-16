# Security Policy

## Supported Versions

Security fixes are provided for the latest `0.x` release line.

| Version | Supported |
| --- | --- |
| Latest `0.x` | Yes |
| Older `0.x` | No |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately through GitHub Private Vulnerability Reporting:

https://github.com/stand-sure-org/repokeel/security/advisories/new

We aim to acknowledge reports within **48 hours** and provide a remediation timeline within **5 business days**.

## Security Boundaries & Design Invariants

`repokeel` interacts with authenticated `gh` sessions, GitHub repository rulesets, local Git workspaces, and global Git hooks. Its security model enforces the following invariants:

1. **No shell interpolation**: External commands (`git`, `gh`, `gitleaks`, `pre-commit`, `specify`) are always invoked via direct argv execution (`exec.CommandContext`), never via `sh -c`.
2. **Strict API and Git input validation**: Organization names, repository names, `owner/repo` refs, and commit SHAs are validated before interpolation; `--` option terminators precede positional refs and `gh api` endpoints.
3. **Human-only global hook mutation**: `repokeel hooks install-global` refuses to write with exit code `6` whenever an AI coding agent / CI environment variable is set or `stdin` is not a real interactive terminal (`golang.org/x/term.IsTerminal`).
4. **Symlink & path confinement**: `hooks diff` refuses symlinks via `os.Lstat` without reading targets; `hooks install-global` and `init` confine writes using `os.OpenRoot` and reject symlink escapes.
5. **Restricted `pr watch --on-merge` execution**: Only bare, root-owned (`uid 0`), non-symlink, non-group/world-writable executable script names inside `/etc/repokeel/on-merge.d/` (with every resolved ancestor directory up to `/` verified root-owned and non-group/world-writable, and pinned via `os.OpenRoot` + `f.Stat()` inode verification) are allowed, executed with zero arguments. Setting up `/etc/repokeel/on-merge.d/` is a human `sudo install` step so unprivileged agents cannot plant hooks. Hooks refuse to fire on PRs that were already `MERGED` before watching started unless `--run-if-already-merged` is explicitly passed.
6. **Untrusted PR content sanitization**: `pr watch` trusts `## Verdict` lines only from `OWNER`/`MEMBER`/`COLLABORATOR` authors or verified bots (`user.type == "Bot"` with matching `performed_via_github_app.slug` in `--trusted-bots`). Untrusted review/comment text is sanitized and wrapped in `[BEGIN UNTRUSTED ...]` / `[END UNTRUSTED ...]` boundaries.
7. **Dry-run by default & single-repo blast radius**: `fix` and `init` default to dry-run (`--apply` required) and `fix` accepts exactly one repository at a time (no bulk `--all` mutation).
