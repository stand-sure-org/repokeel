package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config holds optional user-level defaults loaded from ~/.config/repokeel/config.yaml.
// All fields are optional; repokeel operates with generic open-source defaults when
// no config file is present.
type Config struct {
	Org   string      `yaml:"org" json:"org,omitempty"`
	Audit AuditConfig `yaml:"audit" json:"audit,omitempty"`
	Hooks HooksConfig `yaml:"hooks" json:"hooks,omitempty"`
	PR    PRConfig    `yaml:"pr" json:"pr,omitempty"`
	Init  InitConfig  `yaml:"init" json:"init,omitempty"`

	Release ReleaseConfig `yaml:"release" json:"release,omitempty"`
}

// ReleaseConfig holds settings for `release brief`.
type ReleaseConfig struct {
	// TagCommand is what `release brief` tells the reader to run, for example when only an
	// owner account may push tags. {version}, {commit} and {repo} are filled in.
	TagCommand string `yaml:"tag_command" json:"tag_command,omitempty"`
	// Repos is keyed by "owner/repo", case-insensitive.
	Repos map[string]RepoReleaseConfig `yaml:"repos" json:"repos,omitempty"`
}

// RepoReleaseConfig replaces the built-in critical paths for one repository.
type RepoReleaseConfig struct {
	// CriticalPaths maps a label to a regular expression for changed files.
	CriticalPaths map[string]string `yaml:"critical_paths" json:"critical_paths,omitempty"`
}

// CriticalPaths returns the paths set for ownerRepo, or nil to use the built-in ones.
func (r ReleaseConfig) CriticalPaths(ownerRepo string) map[string]string {
	for name, c := range r.Repos {
		if strings.EqualFold(name, ownerRepo) && len(c.CriticalPaths) > 0 {
			return c.CriticalPaths
		}
	}
	return nil
}

// AuditConfig holds optional org-audit defaults.
type AuditConfig struct {
	StandardChecks []string             `yaml:"standard_checks" json:"standard_checks,omitempty"`
	SkipRepos      []string             `yaml:"skip_repos" json:"skip_repos,omitempty"`
	WorkflowPolicy WorkflowPolicyConfig `yaml:"workflow_policy" json:"workflow_policy,omitempty"`
	// Repos holds per-repo check policy keyed by repository name (case-insensitive).
	Repos map[string]RepoAuditConfig `yaml:"repos" json:"repos,omitempty"`
}

// RepoAuditConfig adds to the org-wide standard checks for one repository.
// Check names are exact check-run contexts, not regexes.
type RepoAuditConfig struct {
	// RequiredChecks must be required on the default branch; audit reports drift
	// when one is not, and `fix --checks` never proposes removing one.
	RequiredChecks []string `yaml:"required_checks" json:"required_checks,omitempty"`
	// IgnoredChecks are never proposed for requiring. An already-required one stays.
	IgnoredChecks []string `yaml:"ignored_checks" json:"ignored_checks,omitempty"`
}

// WorkflowPolicyConfig restricts what audited repos' GitHub Actions workflows may
// reference. The check is off unless an owner or an action is listed.
type WorkflowPolicyConfig struct {
	// ReusableWorkflowOwners lists the owners whose reusable workflows may be called.
	ReusableWorkflowOwners []string `yaml:"reusable_workflow_owners" json:"reusable_workflow_owners,omitempty"`
	// RestrictedActions lists owner/repo actions that steps must not run directly.
	RestrictedActions []string `yaml:"restricted_actions" json:"restricted_actions,omitempty"`
	// ExemptRepos lists owner/repo repositories that may run restricted actions directly.
	ExemptRepos []string `yaml:"exempt_repos" json:"exempt_repos,omitempty"`
	// RequiredReusableWorkflows lists owner/repo/.github/workflows/<file> reusable
	// workflows that some job in every audited repo must call.
	RequiredReusableWorkflows []string `yaml:"required_reusable_workflows" json:"required_reusable_workflows,omitempty"`
	// CallerTemplates maps a required workflow ref to a local file that `fix --callers`
	// adds, by pull request, as .github/workflows/<file name of the ref>.
	CallerTemplates map[string]string `yaml:"caller_templates" json:"caller_templates,omitempty"`
}

// HooksConfig holds optional global hook verification defaults.
type HooksConfig struct {
	ExtraGitignore []string `yaml:"extra_gitignore" json:"extra_gitignore,omitempty"`
	// SkipRepos lists owner/repo origins (case-insensitive) that `hooks doctor`
	// and `hooks fix-entire` leave out when they scan a folder, such as clones of
	// other people's projects. A repo named directly is still handled.
	SkipRepos []string `yaml:"skip_repos" json:"skip_repos,omitempty"`
}

// PRConfig holds optional pull request watcher defaults.
type PRConfig struct {
	TrustedBots []string `yaml:"trusted_bots" json:"trusted_bots,omitempty"`
}

// InitConfig holds optional scaffolding overrides (for example, pointing specific
// project types at an organization's own reusable workflow).
type InitConfig struct {
	ReusableWorkflows map[string]string `yaml:"reusable_workflows" json:"reusable_workflows,omitempty"`
}

// DefaultPath resolves the default repokeel config file path:
// $REPOKEEL_CONFIG -> $XDG_CONFIG_HOME/repokeel/config.yaml -> ~/.config/repokeel/config.yaml.
func DefaultPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("REPOKEEL_CONFIG")); p != "" {
		return p, nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "repokeel", "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "repokeel", "config.yaml"), nil
}

// Load reads and parses the YAML config at path. If path is empty, DefaultPath() is used.
// When explicit is false and the file does not exist, an empty Config and nil error are returned.
func Load(path string, explicit bool) (Config, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			if !explicit {
				return Config{}, nil
			}
			return Config{}, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.Org = strings.TrimSpace(cfg.Org)
	if err := cfg.Audit.validateRepos(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if t := cfg.Release.TagCommand; t != "" && !strings.Contains(t, "{version}") {
		return Config{}, fmt.Errorf("config %s: release.tag_command must contain {version}", path)
	}
	if err := cfg.Hooks.validateSkipRepos(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// validateSkipRepos rejects entries that are not owner/repo. They would never
// match an origin, so the repo would quietly not be skipped.
func (h HooksConfig) validateSkipRepos() error {
	for _, name := range h.SkipRepos {
		owner, repo, ok := strings.Cut(strings.TrimSpace(name), "/")
		if !ok || owner == "" || repo == "" || strings.ContainsAny(owner+repo, "/:") {
			return fmt.Errorf("hooks.skip_repos: %q is not owner/repo", name)
		}
	}
	return nil
}

// validateRepos rejects audit.repos entries that both require and ignore a check,
// or that name the same repository twice in different case.
func (a AuditConfig) validateRepos() error {
	seen := make(map[string]string, len(a.Repos))
	for name, rc := range a.Repos {
		key := strings.ToLower(name)
		if prev, ok := seen[key]; ok {
			return fmt.Errorf("audit.repos: %q and %q name the same repository", prev, name)
		}
		seen[key] = name
		req := make(map[string]bool, len(rc.RequiredChecks))
		for _, c := range rc.RequiredChecks {
			req[c] = true
		}
		for _, c := range rc.IgnoredChecks {
			if req[c] {
				return fmt.Errorf("audit.repos.%s: %q is in both required_checks and ignored_checks", name, c)
			}
		}
	}
	return nil
}

// ResolveOrg resolves the target GitHub organization in priority order:
// explicit flag -> REPOKEEL_ORG env var -> config.yaml org.
func ResolveOrg(flagVal string, cfg Config) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("REPOKEEL_ORG")); v != "" {
		return v
	}
	return strings.TrimSpace(cfg.Org)
}
