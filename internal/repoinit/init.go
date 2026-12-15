package repoinit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
	"github.com/stand-sure-org/repokeel/internal/hooks"
	"github.com/stand-sure-org/repokeel/internal/output"
)

// Pinned GitHub Actions commit SHAs used in generated self-contained workflows.
const (
	actionCheckoutSHA = "11d5960a326750d5838078e36cf38b85af677262" // actions/checkout@v4
	actionSetupGoSHA  = "40f1582b2485089dde7abd97c1529aa768e1baff" // actions/setup-go@v5
	actionSetupPySHA  = "a26af69be951a213d495a4c3e4e4022e16d87065" // actions/setup-python@v5
	actionSetupNodeSH = "49933ea5288caeca8642d1e84afbd3f7d6820020" // actions/setup-node@v4
	actionSetupDotNet = "67a3573c9a986a3f9c594539f4ab511d57bb3ce9" // actions/setup-dotnet@v4
	actionGitleaksSHA = "ff98106e4c7b2bc287b24eaf42907196329070c7" // gitleaks/gitleaks-action@v2
)

// Spec defines parameters for `repokeel init`.
type Spec struct {
	Org                 string `json:"org"`
	Name                string `json:"name"`
	TargetDir           string `json:"target_dir"`
	Visibility          string `json:"visibility"`
	ProjectType         string `json:"project_type"`
	Description         string `json:"description,omitempty"`
	ReusableWorkflow    string `json:"reusable_workflow,omitempty"`
	EnableSpecKit       bool   `json:"enable_speckit"`
	SpecKitIntegration  string `json:"speckit_integration,omitempty"`
	SpecKitExtensionURL string `json:"speckit_extension_url,omitempty"`
	Here                bool   `json:"here"`
	Force               bool   `json:"force"`
	Apply               bool   `json:"apply"`
	SkipRemote          bool   `json:"skip_remote"`
}

// Result reports planned or executed bootstrap steps.
type Result struct {
	Spec           Spec     `json:"spec"`
	Applied        bool     `json:"applied"`
	PlannedSteps   []string `json:"planned_steps"`
	CreatedFiles   []string `json:"created_files,omitempty"`
	SkippedFiles   []string `json:"skipped_files,omitempty"`
	SecurityConfig string   `json:"security_config,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
}

// ValidProjectTypes enumerates supported stack types.
var ValidProjectTypes = map[string]bool{
	"go":      true,
	"python":  true,
	"node":    true,
	"dotnet":  true,
	"generic": true,
}

// Run plans or executes repository initialization.
func Run(ctx context.Context, runner execx.Runner, spec Spec) (Result, error) {
	if runner == nil {
		runner = execx.OSRunner{}
	}
	if spec.Visibility == "" {
		spec.Visibility = "private"
	}
	if spec.Visibility != "private" && spec.Visibility != "public" && spec.Visibility != "internal" {
		return Result{}, output.WithCode(output.ExitUsage, fmt.Errorf("invalid visibility %q (want private, public, or internal)", spec.Visibility))
	}
	if spec.ProjectType == "" {
		spec.ProjectType = "generic"
	}
	if !ValidProjectTypes[spec.ProjectType] {
		return Result{}, output.WithCode(output.ExitUsage, fmt.Errorf("invalid project type %q (want go, python, node, dotnet, or generic)", spec.ProjectType))
	}
	if spec.Here {
		if spec.TargetDir == "" {
			wd, err := os.Getwd()
			if err != nil {
				return Result{}, err
			}
			spec.TargetDir = wd
		}
		if spec.Name == "" {
			spec.Name = filepath.Base(spec.TargetDir)
		}
	} else {
		if spec.Name == "" {
			return Result{}, output.WithCode(output.ExitUsage, fmt.Errorf("repository name is required (or pass --here)"))
		}
		if err := ghclient.ValidateIdent("repo", spec.Name); err != nil {
			return Result{}, output.WithCode(output.ExitUsage, err)
		}
		if spec.TargetDir == "" {
			wd, err := os.Getwd()
			if err != nil {
				return Result{}, err
			}
			spec.TargetDir = filepath.Join(wd, spec.Name)
		}
	}
	if err := ghclient.ValidateIdent("repo", spec.Name); err != nil {
		return Result{}, output.WithCode(output.ExitUsage, err)
	}
	if !spec.SkipRemote {
		if strings.TrimSpace(spec.Org) == "" {
			return Result{}, output.WithCode(output.ExitUsage, fmt.Errorf("organization is required unless --skip-remote is set (pass --org, set REPOKEEL_ORG, or configure org in ~/.config/repokeel/config.yaml)"))
		}
		if err := ghclient.ValidateIdent("org", spec.Org); err != nil {
			return Result{}, output.WithCode(output.ExitUsage, err)
		}
	} else if spec.Org != "" {
		if err := ghclient.ValidateIdent("org", spec.Org); err != nil {
			return Result{}, output.WithCode(output.ExitUsage, err)
		}
	}

	files := scaffoldFiles(spec)
	fileKeys := make([]string, 0, len(files))
	for rel := range files {
		fileKeys = append(fileKeys, rel)
	}
	sort.Strings(fileKeys)

	res := Result{Spec: spec}

	if !spec.SkipRemote {
		res.PlannedSteps = append(res.PlannedSteps,
			fmt.Sprintf("Create %s GitHub repo %s/%s", spec.Visibility, spec.Org, spec.Name),
			fmt.Sprintf("Verify org code-security-configuration and apply standard settings/security on %s/%s", spec.Org, spec.Name),
		)
	}
	for _, rel := range fileKeys {
		res.PlannedSteps = append(res.PlannedSteps, fmt.Sprintf("Scaffold %s", rel))
	}
	if spec.EnableSpecKit {
		res.PlannedSteps = append(res.PlannedSteps, "Initialize Spec Kit via `specify init`")
	}
	res.PlannedSteps = append(res.PlannedSteps, "Initialize git repo (if needed) and install local pre-commit hooks when configured")

	if !spec.Apply {
		return res, nil
	}

	if err := os.MkdirAll(spec.TargetDir, 0o755); err != nil {
		return res, err
	}

	gh := ghclient.New(runner)
	git := gitexec.New(runner)

	// 1. Remote creation & governance settings/security verification
	if !spec.SkipRemote {
		if !git.HasRemote(ctx, spec.TargetDir, "origin") {
			if err := gh.CreateRepo(ctx, spec.Org, spec.Name, spec.Visibility, spec.Description, false); err != nil {
				return res, err
			}
		}
		if cfg, err := gh.GetCodeSecurityConfig(ctx, spec.Org, spec.Name); err == nil && cfg != nil && cfg.Configuration != nil {
			res.SecurityConfig = cfg.Configuration.Name
		}
		aud := audit.NewAuditor(gh)
		if _, err := aud.ApplyFix(ctx, audit.FixOptions{
			Options:  audit.Options{Org: spec.Org},
			Apply:    true,
			Settings: true,
			Security: true,
			Checks:   false,
		}, spec.Name); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("post-create governance sync warning: %v", err))
		}
	}

	// 2. Initialize git repo locally if needed
	if _, err := os.Stat(filepath.Join(spec.TargetDir, ".git")); os.IsNotExist(err) {
		if _, err := runner.Run(ctx, execx.Spec{Dir: spec.TargetDir}, "git", "init", "-b", "main"); err != nil {
			return res, fmt.Errorf("git init: %w", err)
		}
		if !spec.SkipRemote && !git.HasRemote(ctx, spec.TargetDir, "origin") {
			url := fmt.Sprintf("git@github.com:%s/%s.git", spec.Org, spec.Name)
			if _, err := runner.Run(ctx, execx.Spec{Dir: spec.TargetDir}, "git", "remote", "add", "origin", url); err != nil {
				return res, fmt.Errorf("git remote add origin: %w", err)
			}
		}
	}

	// 3. Write scaffold files confined to TargetDir via os.OpenRoot (refuses symlinks/escapes)
	root, err := os.OpenRoot(spec.TargetDir)
	if err != nil {
		return res, err
	}
	defer root.Close()

	for _, rel := range fileKeys {
		content := files[rel]
		relOS := filepath.FromSlash(rel)
		if parent := filepath.Dir(relOS); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return res, fmt.Errorf("mkdir %s: %w", parent, err)
			}
		}
		// Reject symlinks explicitly (including dangling symlinks that os.Stat would miss)
		if fi, err := root.Lstat(relOS); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return res, fmt.Errorf("refusing to write through symlink %s", rel)
			}
			if !spec.Force {
				res.SkippedFiles = append(res.SkippedFiles, rel)
				continue
			}
		} else if !os.IsNotExist(err) {
			return res, err
		}

		flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if !spec.Force {
			flags = os.O_CREATE | os.O_WRONLY | os.O_EXCL
		}
		f, err := root.OpenFile(relOS, flags, 0o644)
		if err != nil {
			return res, fmt.Errorf("write %s: %w", rel, err)
		}
		if _, err := f.WriteString(content); err != nil {
			f.Close()
			return res, err
		}
		if err := f.Close(); err != nil {
			return res, err
		}
		res.CreatedFiles = append(res.CreatedFiles, rel)
	}

	// 4. Optional Spec Kit initialization
	if spec.EnableSpecKit {
		integration := strings.TrimSpace(spec.SpecKitIntegration)
		if integration == "" {
			integration = "claude"
		}
		args := []string{"init", "--here", "--force", "--non-interactive", "--integration", integration, "--script", "sh"}
		if u := strings.TrimSpace(spec.SpecKitExtensionURL); u != "" {
			args = append(args, "--extension", u)
		}
		if _, err := runner.Run(ctx, execx.Spec{Dir: spec.TargetDir}, "specify", args...); err != nil {
			return res, fmt.Errorf("specify init: %w", err)
		}
	}

	// 5. Install repo-local pre-commit hooks if .pre-commit-config.yaml exists
	if _, err := os.Stat(filepath.Join(spec.TargetDir, ".pre-commit-config.yaml")); err == nil {
		if _, err := hooks.InstallRepo(ctx, runner, spec.TargetDir, nil); err != nil {
			return res, err
		}
	}

	res.Applied = true
	return res, nil
}

func scaffoldFiles(spec Spec) map[string]string {
	files := map[string]string{
		".github/workflows/ci.yaml": ciWorkflow(spec.ProjectType, spec.ReusableWorkflow),
		"README.md":                 fmt.Sprintf("# %s\n\n%s\n", spec.Name, strings.TrimSpace(spec.Description)),
	}
	switch spec.ProjectType {
	case "go":
		files[".gitignore"] = fmt.Sprintf("/%s\n*.test\n*.out\ncoverage.html\n", spec.Name)
	case "python":
		files[".gitignore"] = ".venv/\n__pycache__/\n*.pyc\n.pytest_cache/\n"
		files["src/.gitkeep"] = ""
		files["tests/.gitkeep"] = ""
	case "node":
		files[".gitignore"] = "node_modules/\ndist/\n"
		files["src/.gitkeep"] = ""
		files["tests/.gitkeep"] = ""
	case "dotnet":
		files[".gitignore"] = "bin/\nobj/\n"
		files["src/.gitkeep"] = ""
		files["tests/.gitkeep"] = ""
	default:
		files[".gitignore"] = ".DS_Store\n"
		files["scripts/.gitkeep"] = ""
		files["docs/.gitkeep"] = ""
	}
	return files
}

func ciWorkflow(projectType, reusableWorkflow string) string {
	if ref := strings.TrimSpace(reusableWorkflow); ref != "" {
		return fmt.Sprintf(`name: CI

on:
  push:
    branches: [main]
  pull_request:
    branches: [main]
  workflow_dispatch:

permissions:
  contents: read

concurrency:
  group: ${{ github.workflow }}-${{ github.ref }}
  cancel-in-progress: true

jobs:
  checks:
    uses: %s
`, ref)
	}

	header := `name: CI

on:
  push:
    branches: [main]
  pull_request:
    branches: [main]
  workflow_dispatch:

permissions:
  contents: read

concurrency:
  group: ${{ github.workflow }}-${{ github.ref }}
  cancel-in-progress: true

jobs:
`
	secretsJob := fmt.Sprintf(`
  secrets:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@%s # v4
        with:
          fetch-depth: 0
      - uses: gitleaks/gitleaks-action@%s # v2
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
`, actionCheckoutSHA, actionGitleaksSHA)

	switch projectType {
	case "go":
		return header + fmt.Sprintf(`  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@%s # v4
      - uses: actions/setup-go@%s # v5
        with:
          go-version-file: go.mod
      - run: go vet ./...
      - run: go test -race -count=1 ./...
`, actionCheckoutSHA, actionSetupGoSHA) + secretsJob

	case "python":
		return header + fmt.Sprintf(`  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@%s # v4
      - uses: actions/setup-python@%s # v5
        with:
          python-version: "3.12"
      - run: |
          if [ -f requirements.txt ]; then pip install -r requirements.txt; fi
          if [ -f pyproject.toml ]; then pip install -e ".[dev]" || pip install -e .; fi
          pytest
`, actionCheckoutSHA, actionSetupPySHA) + secretsJob

	case "node":
		return header + fmt.Sprintf(`  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@%s # v4
      - uses: actions/setup-node@%s # v4
        with:
          node-version: "22"
      - run: npm ci
      - run: npm test
`, actionCheckoutSHA, actionSetupNodeSH) + secretsJob

	case "dotnet":
		return header + fmt.Sprintf(`  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@%s # v4
      - uses: actions/setup-dotnet@%s # v4
        with:
          dotnet-version: "8.0.x"
      - run: dotnet restore
      - run: dotnet build --no-restore
      - run: dotnet test --no-build
`, actionCheckoutSHA, actionSetupDotNet) + secretsJob

	default:
		return header + fmt.Sprintf(`  lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@%s # v4
      - name: ShellCheck scripts
        run: |
          if [ -d scripts ]; then
            find scripts -type f -name '*.sh' -exec shellcheck {} +
          fi
`, actionCheckoutSHA) + secretsJob
	}
}
