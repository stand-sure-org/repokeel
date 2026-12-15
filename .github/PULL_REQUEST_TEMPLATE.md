## Summary

<!-- Describe what this PR changes and why. -->

## Test Plan

- [ ] Added or updated hermetic unit tests (`t.TempDir()` / `execx.FakeRunner`)
- [ ] `go vet ./...` passes
- [ ] `go test -race -count=1 ./...` passes
- [ ] Updated `README.md` / CLI help text if flags or behavior changed
- [ ] Verified no shell interpolation (`sh -c`), hook bypasses, or symlink escapes introduced
