package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHooksDoctorRunsSpecGuardSelfTest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settings := filepath.Join(t.TempDir(), "settings.json")
	hook := `{"type":"command","if":"%s","command":"/nonexistent/repokeel","args":["spec-guard"],"onFailure":"block"}`
	var groups []string
	for _, tool := range []string{"Write", "Edit"} {
		var hs []string
		for _, dir := range []string{".specify", "specs"} {
			hs = append(hs, strings.Replace(hook, "%s", tool+"(//work/widgets/"+dir+"/**)", 1))
		}
		groups = append(groups, `{"matcher":"`+tool+`","hooks":[`+strings.Join(hs, ",")+`]}`)
	}
	body := `{"hooks":{"PreToolUse":[` + strings.Join(groups, ",") + `]}}`
	if err := os.WriteFile(settings, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runCLI("", "hooks", "doctor", "--spec-guard-settings", settings)
	if err == nil {
		t.Fatal("a broken spec-guard hook must make doctor unhealthy")
	}
	for _, want := range []string{"spec-guard:", settings, "/work/widgets", "hook failed"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	out, _ = runCLI("", "--json", "hooks", "doctor", "--spec-guard-settings", settings)
	var rep struct {
		SpecGuard []struct {
			Path     string   `json:"path"`
			Problems []string `json:"problems"`
		} `json:"spec_guard"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(rep.SpecGuard) != 1 || rep.SpecGuard[0].Path != settings || len(rep.SpecGuard[0].Problems) == 0 {
		t.Errorf("spec_guard = %+v", rep.SpecGuard)
	}
}
