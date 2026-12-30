# repokeel

[![CI](https://github.com/stand-sure-org/repokeel/actions/workflows/ci.yaml/badge.svg)](https://github.com/stand-sure-org/repokeel/actions/workflows/ci.yaml)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](./LICENSE)

**Keep your multi-repository fleet on an even keel.**

`repokeel` is a single-binary Go CLI for GitHub organization governance, repository security posture, centralized global Git hooks, repository bootstrapping, and daily multi-repo Git & PR workflows — designed with strict safety boundaries for both humans and AI coding agents.

---

## Features

| Area | Commands | What it does |
| --- | --- | --- |
| **GitHub Governance & Security** | `audit`, `fix` | Audits repo settings, Secret Scanning, Push Protection, Dependabot, org/repo rulesets, required CI checks, and (optionally) workflow policy across an org. `fix` remediates one repo at a time (dry-run by default; `--apply` required). |
| **Global & Local Git Hooks** | `hooks doctor`, `hooks diff`, `hooks install-repo`, `hooks fix-entire`, `hooks install-global` | Verifies and distributes modular global Git hooks (`~/.config/git/hooks`) that chain cleanly to per-repo `pre-commit` hooks across worktrees. `install-global` refuses AI agents and non-TTY callers (exit `6`). Where Entire has wrapped a global hook, `diff` and `install-global` work on `<hook>.pre-entire` and leave Entire's wrapper in place. `doctor` fails if a wrapper doesn't run the hook it replaced. `doctor <path>` flags Entire clones that sign checkpoint commits (gitsign hangs under launchd); `fix-entire [path...] --apply` sets `sign_checkpoint_commits=false` in their untracked `.entire/settings.local.json`, sparing the checkpoint repo. Folder scans by both leave out origins in `hooks.skip_repos`. |
| **Repository Bootstrapping** | `init` | Scaffolds self-contained GitHub Actions CI (`go`, `python`, `node`, `dotnet`, `generic`), `.gitignore`, optional remote creation & security verification, and local hook installation (dry-run by default). |
| **Daily Git & PR Workflows** | `cleanup`, `branches`, `dirty`, `ignore`, `pr watch`, `pr list` | Safely returns to default branch & prunes merged branches (worktree-aware), inspects local branch age/sync, scans workspaces concurrently for dirty/stashed/unpushed repos, and waits quietly for decisive PR outcomes with prompt-injection sanitization. |
| **Release Decisions** | `release brief` | One read-only page to read before tagging: merges without an approval or with failed checks, critical files, upgrade notes, what passed only on an earlier commit, and what pull requests say was not tried. Never creates a tag |
| **API Key Diagnosis** | `keycheck` | Says why an Anthropic API key does or doesn't work: missing, rejected, usage limit, no credit, rate limited or API trouble. Reads the key from [fnox](https://fnox.jdx.dev), then the environment; uses free calls unless `--paid`; never shows more than the key's last 4 characters. |

---

## Installation

### Homebrew (macOS / Linux)

```sh
brew install stand-sure-org/tap/repokeel
```

### Go Install

```sh
go install github.com/stand-sure-org/repokeel/cmd/repokeel@latest
```

### GitHub Releases

Download a prebuilt archive (`darwin`/`linux`, `amd64`/`arm64`) and verify against `checksums.txt` from the [Releases](https://github.com/stand-sure-org/repokeel/releases) page.

### From Source

```sh
git clone https://github.com/stand-sure-org/repokeel.git
cd repokeel
make install   # installs to ~/.local/bin/repokeel
```

---

## Prerequisites

- **`git`** — required for local hook and workflow commands
- **`gh`** (GitHub CLI, authenticated via `gh auth login`) — required for `audit`, `fix`, `init` (remote), and `pr`
- **`gitleaks`** — required by the embedded global secret-scanning hook (`pre-commit.d/20-gitleaks`)
- **`python3` (3.9+)** — required by the embedded Python pre-commit/pre-push hooks (stdlib only, no third-party packages)
- **`pre-commit`** *(optional)* — only needed for `hooks install-repo`
- **`specify`** *(optional)* — only needed for `init --speckit`

---

## Quick Start

```sh
# 1. Audit an entire GitHub organization (read-only)
repokeel audit --org your-org --fail-on-drift

# 2. Preview governance & security fixes for a single repo (dry-run)
repokeel fix my-service --org your-org

# 3. Apply fixes for that single repo
repokeel fix my-service --org your-org --apply

# 4. Check global & per-repo Git hook health (per repo, also flags a local
#    core.hooksPath that bypasses the global hooks, and repo-local hooks that
#    still carry their own agent-ledger code). It also runs the spec-guard
#    self-test for each Claude Code settings file that configures spec-guard
#    (managed settings and ~/.claude/settings.json; override with
#    --spec-guard-settings), for the roots those hooks guard.
repokeel hooks doctor ~/repos

# 5. Install canonical global hooks interactively (human terminal only)
repokeel hooks install-global

# 6. Scan a workspace for dirty, stashed, detached, or unpushed repos
repokeel dirty ~/repos

# 7. Clean up a repo after a PR merges (switch to default branch, ff-only pull, prune merged branches)
repokeel cleanup .

# 8. Wait quietly for one decisive PR outcome
repokeel pr watch 42 --repo your-org/my-service
```

Add `--json` to any subcommand for structured JSON output on stdout.

---

### Which GitHub account it needs

`repokeel` uses whatever account `gh` is signed in as, and most of it works without owner rights:

| Command | Needs |
|---|---|
| `audit`, `release brief`, `pr` | Read access. Organization rulesets are read through each repository, so no organization owner is needed |
| `fix` (dry run), `fix --callers --apply` | Write access |
| `fix --apply` for settings, security, checks or rulesets | Repository admin. Without it, `fix` stops before changing anything. Creating a repository's first required-checks ruleset also takes an organization owner, if the organization has branch rulesets, to copy who may bypass them |

---

## Configuration (`~/.config/repokeel/config.yaml`)

`repokeel` works with zero configuration using generic open-source defaults. You can optionally place personal or organization defaults in `~/.config/repokeel/config.yaml` (or set `$REPOKEEL_CONFIG` / `--config`):

```yaml
# Default GitHub org (overridden by --org or $REPOKEEL_ORG)
org: your-org

audit:
  # Optional custom regexes for standard CI checks (overridden by --checks-file)
  standard_checks:
    - "^CI / test$"
    - "^Secrets Detection \\(Gitleaks\\)$"
  # Repos left out of an org-wide audit (case-insensitive); `audit <repo>` still audits them
  skip_repos:
    - "your-org-checkpoints"
  # Per-repo check policy (repo names case-insensitive; check names exact, not regexes).
  # required_checks: audit reports drift when one is not required by an active ruleset,
  #   and `fix --checks` adds it once seen on a recent merged PR (never removes it).
  # ignored_checks: never proposed for requiring; an already-required one stays.
  repos:
    your-service:
      required_checks: ["test"]
      ignored_checks: ["merge-checks / outdated"]
  # Optional workflow policy; unset means workflow files are never read
  workflow_policy:
    # Only these owners' reusable workflows may be called (include your own org)
    reusable_workflow_owners:
      - your-org
    # Actions that must go through a reusable workflow instead of being run directly
    restricted_actions:
      - "vendor/deploy-action"
    # Repos that may run restricted actions directly, such as the one hosting the reusable workflow
    exempt_repos:
      - "your-org/ci"
    # Reusable workflows some job in every repo must call (any ref, any workflow file name);
    # the repo that defines one may call it with a local ./.github/workflows/ path
    required_reusable_workflows:
      - "your-org/ci/.github/workflows/claude-code-review.yml"
    # Files `fix --callers` adds, by PR, for repos missing a required workflow caller
    caller_templates:
      "your-org/ci/.github/workflows/claude-code-review.yml": "~/.config/repokeel/callers/claude-code-review.yml"

hooks:
  # Additional entries required in your global gitignore by `hooks doctor`
  extra_gitignore:
    - ".env.local"
  # Clones that `hooks doctor <folder>` and `hooks fix-entire <folder>` leave out, by
  # origin (owner/repo, case-insensitive); naming a clone's own path still handles it
  skip_repos:
    - "upstream-org/their-project"

pr:
  # Additional GitHub App bots trusted for `## Verdict` extraction
  # (always requires user.type == "Bot" and matching performed_via_github_app.slug)
  trusted_bots:
    - "my-review-bot[bot]"

init:
  # Optional org reusable workflows per project type (otherwise self-contained CI is generated)
  reusable_workflows:
    go: "your-org/ci/.github/workflows/go.yml@<40-char-commit-sha>"
```

If only an owner account may push tags, `release.tag_command` sets the command `release brief` shows instead of `git tag … && git push …`. It must contain `{version}`; `{commit}` and `{repo}` are optional:

```yaml
release:
  tag_command: "my-owner-tag-script {version}"
```

The workflow policy reads `.github/workflows/*.yml` and `*.yaml` on each repo's default branch. Matches appear in a `Workflows` column and as `workflow_findings` in JSON, and count as drift. So do files that can't be parsed and scans that fail. It can't tell whether a workflow is disabled in GitHub, so disabled ones are reported too, and it doesn't look inside composite actions.

Organization resolution priority: `--org` flag → `REPOKEEL_ORG` env var → `org` in `config.yaml`.

### Setting Up `pr watch --on-merge` Hooks (Human `sudo` Step)

To prevent unprivileged processes or AI agents from planting post-merge hooks, `repokeel pr watch --on-merge <name>` only executes bare script names installed under `/etc/repokeel/on-merge.d/` with **root ownership (`uid 0`)** and non-group/world-writable permissions across the directory chain:

```sh
# macOS (group: wheel) — on Linux, use `-g root`
sudo install -d -o root -g wheel -m 755 /etc/repokeel /etc/repokeel/on-merge.d
sudo install -o root -g wheel -m 755 ./my-post-merge-script /etc/repokeel/on-merge.d/
```

---

## Embedded Global Git Hooks

`repokeel hooks install-global` manages a modular `~/.config/git/hooks/` layout that runs global checks first and then chains to each repository's local `.git/hooks/<stage>` (worktree-safe via `--git-common-dir`):

- `pre-commit.d/10-default-branch` — prevents accidental direct commits to the default branch
- `pre-commit.d/20-gitleaks` — runs `gitleaks` on staged changes, even when the repository has its own gitleaks hook, since many of those don't scan what is being committed. `hooks doctor <path>` flags those, and a `.gitleaks.toml` that turns off the built-in rules, which this hook uses too
- `pre-commit.d/25-no-gitleaks-bypass` — blocks unreviewed inline gitleaks allow directives and `.gitleaksignore` edits
- `pre-commit.d/30-conflict-markers` — blocks unresolved merge conflict markers
- `pre-commit.d/35-sensitive-files` — blocks committing private keys, `.env` secrets, and credentials
- `pre-commit.d/40-large-files` — blocks accidental large binary blobs
- `pre-commit.d/42-blast-radius` — warns/blocks oversized commits
- `pre-commit.d/45-case-collisions` — catches case-insensitive filename collisions across macOS/Windows/Linux
- `pre-commit.d/50-speckit` — optional Spec Kit artifact sync & safe-config guard (no-op outside Spec Kit repos); out-of-sync features block under `specs/` and only warn under `.specify/specs/` and `.specify/features/`
- `pre-commit.d/52-spec-guard` — opt-in warning when staged changes reword Spec Kit rules or witnesses, or mark work done without evidence (see [Spec Guard](#spec-guard-claude-code-hook))
- `pre-commit.d/60-ci-and-test-audit` — warns on CI/guardrail edits and newly skipped tests
- `pre-commit.d/90-ledger-add`, `post-commit.d/10-ledger-finalize` and `post-rewrite.d/10-ledger-rewrite` — record agent commits in `.git/agent-ledger/chains.json` (no-op unless `~/.claude/scripts/claude-ledger` exists; opt out per repository with `git config --local hooks.ledger false`)
- `pre-push.d/10-no-force-push-default` — prevents force-pushing or deleting the default branch

---

## Spec Guard (Claude Code Hook)

`repokeel spec-guard` is a Claude Code `PreToolUse` hook for `Write` and `Edit`. It uses no network and no model. It asks you before an agent:

- changes, removes, moves or hides text in `.specify/memory/constitution.md`
- changes or removes a witness (`W1`, `W2`, …) in a feature's `DECISION`, `SPEC`, `DESIGN`, `PLAN` or `tasks` file
- marks work done in `PLAN.md` or `tasks.md` when that section has no code block showing a `$ command` and its output

It also warns, without asking, when an edit to a feature document newly cites:

- an ID that its home document doesn't define (yet): `D…` in `DECISION`, `W…` in the constitution or `SPEC`, `FR-…`/`NFR-…` in `SPEC`. A family the home document never defines isn't checked, and the `**Changes:**` paragraph and code blocks are skipped.
- a version of a sibling document later than that document's `**Version:**`, such as `from DECISION 0.12` when DECISION is at 0.11. In the header any `DECISION 0.12` counts; in the body only `DECISION v0.12` or `DECISION version 0.12` does, since a bare number there is usually a section.
- a new requirement (`FR-…`/`NFR-…`) that names no source: another `D`, `W`, `FR` or `NFR` ID, an owner answer (`Q3`), a constitution rule (`rule 3`), or a `source:` note, in the row or its section heading. This only applies when the feature's DECISION defines `D` IDs, and existing requirements aren't judged.

Features can live in `.specify/features/`, `.specify/specs/` or `specs/`, in either filename case. Additions to a constitution only warn. If the guard can't read a file it asks, and if it crashes or is missing Claude Code blocks the edit. It doesn't see edits made through shell commands (the commit check below covers those), and it can't judge whether recorded output is genuine.

```sh
# Print hook entries for one repository; leave out --root to cover every repository
repokeel spec-guard --print-settings --root /path/to/repo

# Run the installed entries against sample edits
repokeel spec-guard --self-test --settings /path/to/settings.json --root /path/to/repo
```

Merge the entries into a Claude Code settings file yourself. If your managed settings set `allowManagedHooksOnly`, Claude Code silently ignores hooks in project and user settings, so the entries must go in the managed file; the self-test reports this. In unattended runs, where nobody can answer, Claude Code denies an edit the guard asks about.

Point the hook at a copy of `repokeel` that agents can't overwrite. To turn the guard off, remove the entries.

### At commit time

The global `pre-commit.d/52-spec-guard` check applies the same rules to what is staged (HEAD against the index, so partly staged files are judged by what will be committed). It catches spec edits made with `sed` or a script. It only warns: the commit always goes ahead. It skips merge commits, whose changes were checked on their own branch.

```sh
git config --local hooks.specguard true                  # opt in, per repository
git config hooks.specguardCommand /path/to/repokeel      # optional; default: repokeel on PATH
repokeel spec-guard --staged                             # the same check, run by hand
```

If the program is missing or too old to have `--staged`, the check prints one line saying so. `SKIP=spec-guard git commit ...` skips it once.

---

## Exit Codes

### Standard subcommands (`audit`, `fix`, `hooks`, `init`, `cleanup`, `branches`, `dirty`, `ignore`, `pr list`)

| Code | Meaning |
| --- | --- |
| `0` | Success / clean |
| `1` | Drift detected (`audit --fail-on-drift`, `hooks doctor`) or operational failure |
| `2` | Invalid flags, arguments, or missing required configuration |
| `6` | Refused by security policy (e.g., agent or non-TTY caller invoking `hooks install-global`) |

### `keycheck`

| Code | Meaning |
| --- | --- |
| `0` | The key works |
| `1` | Refused for another reason |
| `2` | Invalid flags or arguments |
| `3` | No key found under that name |
| `4` | Key rejected |
| `5` | Usage limit reached |
| `7` | Credit balance too low |
| `8` | Rate limited |
| `9` | API unreachable or in trouble |

### `pr watch`

| Code | State |
| --- | --- |
| `0` | `GREEN` (checks passed and held continuously green) |
| `1` | `FAILED` |
| `2` | `CHANGES_REQUESTED` |
| `3` | `MERGED` (and `--on-merge` succeeded, if configured) |
| `4` | `CLOSED` |
| `5` | `CONFLICT` |
| `6` | `MERGED_HOOK_FAILED` |
| `7` | `PENDING` (when `--once` is set) |
| `8` | `TIMEOUT` |
| `9` | Operational or usage error |

---

## Security Model

See [SECURITY.md](./SECURITY.md) for the full threat model, security invariants, and private vulnerability reporting instructions.

## License

Copyright 2026 Stand Sure. Licensed under the [Apache License 2.0](./LICENSE). See [THIRD_PARTY_LICENSES.md](./THIRD_PARTY_LICENSES.md) for third-party dependency attributions.
