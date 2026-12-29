package hooks

import (
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var gitleaksScanRE = regexp.MustCompile(`gitleaks(?:\s+-\S+)*\s+(detect|protect|git)\b`)

// UnstagedGitleaksHooks returns the ids of the gitleaks hooks in a pre-commit config
// that don't scan the changes being committed. `detect` (or `git`) reads committed
// history, and `protect` without --staged reads unstaged changes, so a new secret
// passes. A hook with no entry of its own uses the upstream one, which is right.
func UnstagedGitleaksHooks(configPath string) ([]string, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var config struct {
		Repos []struct {
			Hooks []struct {
				ID    string   `yaml:"id"`
				Entry string   `yaml:"entry"`
				Args  []string `yaml:"args"`
			} `yaml:"hooks"`
		} `yaml:"repos"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	var ids []string
	for _, repo := range config.Repos {
		for _, hook := range repo.Hooks {
			command := hook.Entry + " " + strings.Join(hook.Args, " ")
			// --no-git reads the files themselves, staged content included.
			if gitleaksScanRE.MatchString(command) && !strings.Contains(command, "--staged") && !strings.Contains(command, "--no-git") {
				ids = append(ids, hook.ID)
			}
		}
	}
	return ids, nil
}
