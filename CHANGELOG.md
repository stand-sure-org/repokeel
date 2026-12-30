# Changelog

All notable changes to `repokeel` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- **`release brief <owner/repo>`**: One read-only page to read before tagging a release. It lists merges without an approval or with failed checks, critical files, upgrade notes, checks that passed on the exact commit or only on an earlier one, and what pull requests say was not tried. It recommends hold, your call or go, and calls anything it can't find out unknown. Critical paths can be set per repository in the config.
- **`keycheck [SECRET_NAME]`**: Says why an Anthropic API key does or doesn't work, with a distinct exit code for each cause and the workspace and organization it belongs to. Reads the key from fnox or the environment, uses free calls unless `--paid`, and never shows more than the key's last 4 characters.
- **`audit` workflow policy**: Optional `audit.workflow_policy` config that reports workflow steps running a restricted action directly and jobs calling reusable workflows from owners outside an allowlist. Off by default, with no extra API calls until configured.
- **`spec-guard`**: Claude Code hook that asks before an agent changes a constitution or witness, or marks work done without a recorded command and its output. Includes `--print-settings` and a `--self-test` that runs the installed hooks and reports managed settings that would make Claude Code ignore them.

- **`spec-guard --staged` and `pre-commit.d/52-spec-guard`**: Commit-time check that applies the spec-guard rules to staged changes, so spec edits made through shell commands are caught too. Opt-in per repository (`hooks.specguard`), warn-only, skips merge commits, and explains a missing or outdated `repokeel`.

- **`spec-guard` unsourced requirements**: A new `FR`/`NFR` requirement that names no source (an ID, `Q` answer, constitution rule or `source:` note, in the row or its heading) now warns, in features whose DECISION defines `D` IDs.
- **`spec-guard` citation warnings**: Edits that newly cite an undefined `D`, `W`, `FR` or `NFR` ID, or a sibling document version later than its own, now warn (never ask), at edit time and in `--staged`.

- **`hooks doctor` runs the spec-guard self-test**: For each Claude Code settings file that configures spec-guard (the managed settings and `~/.claude/settings.json` by default, or `--spec-guard-settings`), it works out the guarded roots and runs `spec-guard --self-test` for them. A failing self-test makes doctor report issues; no spec-guard hooks at all is only noted.

- **`hooks fix-entire` and an Entire signing check in `hooks doctor`**: Doctor flags an Entire-enabled clone whose effective `sign_checkpoint_commits` (local settings over the tracked ones) is not false, since signed checkpoint commits wait on gitsign under launchd. `fix-entire [path...] --apply` writes `false` to the clone's untracked `.entire/settings.local.json`, keeping its other keys and mode; it skips the checkpoint repository and clones without Entire, and never edits the tracked `settings.json`.

- **`hooks.skip_repos` config**: `owner/repo` origins (case-insensitive) that `hooks doctor <folder>` and `hooks fix-entire <folder>` leave out, such as clones of other people's projects. Skips are listed in the text and JSON output. As with `audit.skip_repos`, naming a clone's path directly still handles it. An entry that is not `owner/repo` is a config error, since it would never match.

- **Agent ledger hooks**: `pre-commit.d/90-ledger-add`, `post-commit.d/10-ledger-finalize` and `post-rewrite.d/10-ledger-rewrite` are now part of the embedded hooks, so they are tested and `hooks install-global` installs them. They do nothing without `~/.claude/scripts/claude-ledger`.

- **`scripts/test-macos.sh <pr-number> [--post]`**: Runs vet and the tests on a maintainer's Mac against a pull request's exact head commit, and can record the result as a `macos-local` commit status. Refuses pull requests from forks.

- **`release.tag_command` config**: The command `release brief` tells you to run, for organizations where only an owner account may push tags.

### Fixed
- **`audit` and `fix` without organization-owner rights**: The audit read the organization's rulesets from an owner-only endpoint and ignored the refusal, so it called ordinary rulesets `custom` and missed redundant ones. It now reads them through each repository, and counts only enforced ones. Rulesets it can't read are `unknown` and count as drift. `fix --apply` stops before changing anything when the account isn't a repository admin, and never writes a ruleset when GitHub hides who may bypass it.
- **Secrets could be committed past a repository's own gitleaks hook**: `pre-commit.d/20-gitleaks` stood aside whenever the repository had a pre-commit hook id starting with `gitleaks`, even one that runs `gitleaks detect` (committed history), `gitleaks protect` without `--staged` (unstaged changes), or only checks that gitleaks is installed. It now always scans the staged changes, and `hooks doctor <path>` flags such hooks.
- **`hooks doctor <path>` called weak gitleaks setups healthy**: It now also flags a `.gitleaks.toml` that turns off the built-in rules (it asks gitleaks to find a made-up token), a `gitleaks git --staged` hook that is given file names, and a hook that runs gitleaks in Docker, where commits made in a git worktree always pass. It also recognises scan commands after an image tag or a flag with a value.
- **Agent ledger lost or misplaced entries**: An old entry that was never finalized could swallow later commits to the same files, or be given their SHA and break the hash chain. `ledger-add` now records which entry and staged content belong to the commit, and `ledger-finalize` checks that record, so amends, cherry-picks and refused commits no longer take another commit's entry. The hooks no longer write to a sealed chain when finalizing, or change the hashes of a chain that fails verification.
- **Global hooks cut off by `entire enable`**: The global dispatchers contained the text Entire uses to recognise its own hooks, so Entire's wrappers never ran them: no force-push guard on the default branch, no ledger hooks and no repo-local hooks of those types. The templates no longer contain it. `hooks doctor` now fails, and `hooks diff` and `install-global` warn, when an Entire wrapper doesn't run the hook it replaced. To repair a machine, run `hooks install-global`, then `entire configure --force --local` in a repo that already uses Entire.
- **`50-speckit` feature layouts**: The spec/plan/tasks sync check now also covers `.specify/specs/` and `.specify/features/` (as warnings) and accepts either filename case. Previously it only checked lowercase names under `specs/`.
- **`fix --callers` after a failed run**: It now uses its leftover branch when that has no commits of its own, instead of failing with `Reference already exists`. It also checks for the `workflow` scope before creating the branch.
- **Template tests** no longer leave `__pycache__` in `internal/hooks/templates/`, where `go:embed` would bundle it into local builds.

## [0.1.1] - 2026-12-16

### Security
- **`pr watch --on-merge` root ownership**: Moved the trusted on-merge hook directory to `/etc/repokeel/on-merge.d` and required root ownership (`uid 0`) and non-group/world-writable permissions across the script, `on-merge.d`, parent `/etc/repokeel`, and resolved ancestor chain up to `/` (handling macOS `/etc` -> `/private/etc`), pinned via `os.OpenRoot` + `f.Stat()` inode verification and executing the resolved real path.

### Fixed
- **`gitexec.DefaultBranch`**: Verifies that the target of `refs/remotes/<remote>/HEAD` still exists remotely or locally before trusting a stale symref.
- **`ghclient.ValidateIdent`**: Allows single-leading-dot GitHub repository names (such as org-level `.github` repos) while continuing to reject `.`, `..`, any `..` substring, leading `-`, and path/query separators.

## [0.1.0] - 2026-12-15

### Added
- **GitHub Governance & Security**: `audit` (concurrent read-only org/repo audit) and `fix` (single-repo dry-run-first remediation for repo settings, Secret Scanning, Push Protection, Dependabot, required status checks, and redundant ruleset pruning).
- **Global & Local Git Hooks**: `hooks doctor`, `hooks diff`, `hooks install-repo`, and human-TTY-only `hooks install-global` with embedded modular pre-commit and pre-push checks.
- **Repository Bootstrapping**: `init` scaffolding self-contained SHA-pinned GitHub Actions CI workflows (`go`, `python`, `node`, `dotnet`, `generic`), optional remote creation, and `os.OpenRoot` symlink-safe file creation.
- **Daily Workflows**: `cleanup` (worktree-safe default branch sync and merged-branch pruning), `branches`, `dirty` (concurrent workspace scan with symlink root resolution, stash counts, and `repokeel.ignore`), `ignore`, `pr list`, and `pr watch`.
- **Security Hardening**:
  - `pr watch --on-merge` restricted to bare, non-symlink, non-group/world-writable executable script names in `~/.config/repokeel/on-merge.d/` with zero arguments and already-merged refusal.
  - `pr watch` author trust verification (`OWNER`/`MEMBER`/`COLLABORATOR` or verified `--trusted-bots`) and prompt-injection sanitization + untrusted boundary framing.
  - Strict validation of org/repo/`owner/repo`/SHA identifiers and `--` terminators across `gh api` and `git`.
  - Real terminal check (`golang.org/x/term.IsTerminal`), `os.Lstat` symlink refusal, and `os.OpenRoot` confinement.
- **Configuration**: Optional `~/.config/repokeel/config.yaml` support for personal/organization defaults.
