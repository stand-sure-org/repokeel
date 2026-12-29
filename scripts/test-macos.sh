#!/usr/bin/env bash
# Run a pull request's vet and tests on this Mac, against the PR's exact head commit.
#
#   scripts/test-macos.sh <pr-number> [--post]
#
# --post records the result on that commit as the `macos-local` status, using your gh login.
#
# The PR's code runs with your account's access, so only branches of this repository are
# accepted, never forks. This is not a sandbox: read the change first.
#
# Exit codes: 0 passed, 1 vet or tests failed, 2 refused or could not run.
set -euo pipefail

die() {
  echo "test-macos: $*" >&2
  exit 2
}

usage="usage: scripts/test-macos.sh <pr-number> [--post]"
pr=""
post=false
for arg in "$@"; do
  case "$arg" in
    --post) post=true ;;
    *[!0-9]* | "") die "$usage" ;;
    *)
      [[ -z "$pr" ]] || die "$usage"
      pr="$arg"
      ;;
  esac
done
[[ -n "$pr" ]] || die "$usage"
[[ "$(uname -s)" == Darwin ]] || die "this must run on macOS"

root="$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)" || die "not in a git repository"
cd "$root"

repo="$(gh repo view --json nameWithOwner -q .nameWithOwner)" || die "can't read the repository from GitHub"
info="$(gh pr view "$pr" --repo "$repo" --json state,isCrossRepository,headRefOid \
  -q '[.state, .isCrossRepository, .headRefOid] | @tsv')" || die "can't read PR #$pr"
IFS=$'\t' read -r state fork sha <<<"$info"
[[ "$state" == OPEN ]] || die "PR #$pr is $state"
[[ "$fork" == false ]] || die "PR #$pr comes from a fork; its code must not run on this machine"
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "unexpected head commit: $sha"

git fetch --quiet origin "refs/pull/$pr/head" || die "can't fetch PR #$pr"
fetched="$(git rev-parse FETCH_HEAD)"
[[ "$fetched" == "$sha" ]] || die "PR #$pr moved while fetching ($fetched, expected $sha); run again"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/repokeel-macos.XXXXXX")"
cleanup() {
  cd "$root" || true
  git worktree remove --force "$tmp/src" || true
  rm -f "$tmp/vet.log"
  rmdir "$tmp" || true
}
trap cleanup EXIT
trap 'exit 130' INT TERM

git worktree add --quiet --detach "$tmp/src" "$sha" || die "can't check out $sha"
cd "$tmp/src"

platform="macOS $(sw_vers -productVersion) $(uname -m), $(go env GOVERSION)"
echo "Testing PR #$pr at $sha on $platform"

# CI gives its tests no GitHub token, so don't hand ours to these.
run_go() { env -u GITHUB_TOKEN -u GH_TOKEN go "$@"; }

run_go vet ./... >"$tmp/vet.log" 2>&1 &
vet_pid=$!
failed=""
run_go test -race -count=1 ./... || failed="tests"
if ! wait "$vet_pid"; then
  failed="vet${failed:+ and $failed}"
  cat "$tmp/vet.log" >&2
fi

if [[ -z "$failed" ]]; then
  result=success
  summary="vet and tests passed"
else
  result=failure
  summary="$failed failed"
fi
echo "Result for $sha: $summary"

if $post; then
  gh api --method POST "repos/$repo/statuses/$sha" \
    -f state="$result" -f context=macos-local -f description="$summary on $platform" >/dev/null ||
    die "the result was not posted"
  echo "Posted as macos-local on $sha"
fi

[[ "$result" == success ]]
