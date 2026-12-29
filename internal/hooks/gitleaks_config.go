package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// gitleaksScanRE finds the scan command after an optional image tag and flags,
// where a flag may be followed by its value.
var gitleaksScanRE = regexp.MustCompile(`gitleaks(?:[:@]\S+)?(?:\s+-\S+(?:\s+[^-\s]\S*)??)*\s+(detect|protect|git)\b`)

// Upstream's own hooks, for configs that don't override them.
const upstreamGitleaksArgs = "git --pre-commit --redact --staged --verbose"

type preCommitHook struct {
	ID            string   `yaml:"id"`
	Entry         string   `yaml:"entry"`
	Args          []string `yaml:"args"`
	Language      string   `yaml:"language"`
	PassFilenames *bool    `yaml:"pass_filenames"`
}

// GitleaksHookIssues returns what is wrong with the gitleaks hooks in a
// pre-commit config that can let a secret through, one issue per hook.
func GitleaksHookIssues(configPath string) ([]string, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var config struct {
		Repos []struct {
			Repo  string          `yaml:"repo"`
			Hooks []preCommitHook `yaml:"hooks"`
		} `yaml:"repos"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	var issues []string
	for _, repo := range config.Repos {
		upstream := strings.HasSuffix(strings.TrimSuffix(repo.Repo, ".git"), "/gitleaks/gitleaks")
		for _, hook := range repo.Hooks {
			if upstream {
				hook = withUpstreamDefaults(hook)
			}
			if issue := gitleaksHookIssue(hook); issue != "" {
				issues = append(issues, "hook "+hook.ID+" in .pre-commit-config.yaml "+issue)
			}
		}
	}
	return issues, nil
}

func withUpstreamDefaults(hook preCommitHook) preCommitHook {
	image, language := "gitleaks ", "system"
	switch hook.ID {
	case "gitleaks":
		language = "golang"
		if hook.PassFilenames == nil {
			hook.PassFilenames = new(bool)
		}
	case "gitleaks-docker":
		image, language = "zricethezav/gitleaks ", "docker_image"
	}
	if hook.Entry == "" {
		hook.Entry = image + upstreamGitleaksArgs
	}
	if hook.Language == "" {
		hook.Language = language
	}
	return hook
}

func gitleaksHookIssue(hook preCommitHook) string {
	command := hook.Entry + " " + strings.Join(hook.Args, " ")
	scan := gitleaksScanRE.FindStringSubmatch(command)
	// --no-git reads the files themselves, staged content included.
	if scan == nil || strings.Contains(command, "--no-git") {
		return ""
	}
	// `detect` (or `git`) reads committed history, and `protect` reads unstaged changes.
	if !strings.Contains(command, "--staged") {
		return "doesn't scan the changes being committed (use: gitleaks git --staged --redact with pass_filenames: false, or remove it, since the global hook already does that)"
	}
	if strings.HasPrefix(hook.Language, "docker") {
		return "runs gitleaks in Docker, which can't read a git worktree, so any commit made in one passes (use the gitleaks hook from github.com/gitleaks/gitleaks, or remove it, since the global hook already scans)"
	}
	// `gitleaks git` takes one argument: the repository to scan. pre-commit adds file
	// names to the command itself; behind a shell or a script they don't reach gitleaks.
	program, _, _ := strings.Cut(strings.TrimSpace(hook.Entry), " ")
	if scan[1] == "git" && filepath.Base(program) == "gitleaks" && (hook.PassFilenames == nil || *hook.PassFilenames) {
		return "gives gitleaks file names, which it takes as the repository to scan, so a secret can pass (add: pass_filenames: false)"
	}
	return ""
}

// GitleaksConfigIssue says whether a repository's .gitleaks.toml stops gitleaks from
// finding ordinary secrets. A config without `[extend] useDefault = true` replaces the
// built-in rules, for the global hook too. It asks gitleaks to find a made-up GitHub
// token, since a config can also get the rules through another file.
func GitleaksConfigIssue(ctx context.Context, runner execx.Runner, repoDir string) string {
	const name, found = ".gitleaks.toml", 3
	if _, err := os.Stat(filepath.Join(repoDir, name)); err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte("repokeel gitleaks probe"))
	probe := "ghp_" + hex.EncodeToString(sum[:])[:36] + "\n"
	res, err := runner.Run(ctx, execx.Spec{Dir: repoDir, Stdin: strings.NewReader(probe)},
		"gitleaks", "stdin", "--no-banner", "--redact", "--exit-code", "3", "--config", name)
	switch {
	case res.ExitCode == found, res.ExitCode < 0: // found it, or no gitleaks (reported above)
		return ""
	case res.ExitCode == 0:
		return name + " misses an ordinary GitHub token, so the built-in rules are off here, for the global hook too (add: [extend] useDefault = true)"
	default:
		return "gitleaks can't load " + name + ": " + err.Error()
	}
}
