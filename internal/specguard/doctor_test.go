package specguard_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/specguard"
)

func TestConfiguredRoots(t *testing.T) {
	for _, tc := range []struct {
		name      string
		settings  specguard.Settings
		wantRoots []string
		wantFound bool
	}{
		{name: "none", wantFound: false},
		{name: "anywhere", settings: recommended(t, "rk"), wantFound: true},
		{name: "two roots", settings: recommended(t, "rk", "/work/b", "/work/a"), wantRoots: []string{"/work/a", "/work/b"}, wantFound: true},
	} {
		roots, found := specguard.ConfiguredRoots(tc.settings)
		if found != tc.wantFound || !reflect.DeepEqual(roots, tc.wantRoots) {
			t.Errorf("%s: got %v %v, want %v %v", tc.name, roots, found, tc.wantRoots, tc.wantFound)
		}
	}
}

func TestDoctorChecksEachConfiguredFile(t *testing.T) {
	skipRaceExitDelay(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	good := writeSettings(t, recommended(t, exe, "/work/widgets"))
	broken := writeSettings(t, recommended(t, "/nonexistent/repokeel"))
	unrelated := writeFile(t, t.TempDir(), "settings.json", `{"hooks":{}}`)
	missing := filepath.Join(t.TempDir(), "none.json")

	got, err := specguard.Doctor(context.Background(), []string{good, broken, unrelated, missing}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 checked files (the ones with spec-guard hooks), got %+v", got)
	}
	if got[0].Path != good || len(got[0].Problems) != 0 || !reflect.DeepEqual(got[0].Roots, []string{"/work/widgets"}) {
		t.Errorf("good file: %+v", got[0])
	}
	if got[1].Path != broken || len(got[1].Problems) == 0 || !strings.Contains(strings.Join(got[1].Problems, "\n"), "hook failed") {
		t.Errorf("broken file must report the failing hook: %+v", got[1])
	}
}

func TestDoctorUnreadableSettingsIsAProblem(t *testing.T) {
	bad := writeFile(t, t.TempDir(), "settings.json", `{"hooks": "spec-guard"`)
	got, err := specguard.Doctor(context.Background(), []string{bad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Problems) == 0 {
		t.Fatalf("an unparsable settings file must be reported, got %+v", got)
	}
}
