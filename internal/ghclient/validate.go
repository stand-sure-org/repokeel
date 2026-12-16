package ghclient

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	validOrgRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	validRepoRE = regexp.MustCompile(`^[A-Za-z0-9.][A-Za-z0-9._-]{0,99}$`)
	validSHARE  = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
)

// ValidateIdent ensures a GitHub org or repo name cannot traverse API paths or inject flags.
// GitHub repository names may start with a single leading dot (e.g. ".github"), while
// ".", "..", any ".." sequence, leading "-", and path/query separators are rejected.
func ValidateIdent(kind, value string) error {
	if value == "" || value == "." || value == ".." || strings.Contains(value, "..") {
		return fmt.Errorf("invalid GitHub %s %q", kind, value)
	}
	re := validOrgRE
	if kind == "repo" {
		re = validRepoRE
	}
	if !re.MatchString(value) {
		return fmt.Errorf("invalid GitHub %s %q", kind, value)
	}
	return nil
}

// ValidateOwnerRepo validates an "owner/repo" string and returns (owner, repo).
func ValidateOwnerRepo(ownerRepo string) (string, string, error) {
	owner, repo, ok := strings.Cut(ownerRepo, "/")
	if !ok || strings.Contains(repo, "/") {
		return "", "", fmt.Errorf("invalid owner/repo %q", ownerRepo)
	}
	if err := ValidateIdent("org", owner); err != nil {
		return "", "", err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return "", "", err
	}
	return owner, repo, nil
}

// ValidateSHA validates a Git commit SHA hex string.
func ValidateSHA(sha string) error {
	if !validSHARE.MatchString(sha) {
		return fmt.Errorf("invalid commit SHA %q", sha)
	}
	return nil
}
