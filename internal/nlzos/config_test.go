package nlzos

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleConfig = `
script_directory = "scripts"
default_profiles = ["base", "desktop", "cli"]

[profiles.base]
packages = ["jq", "rsync"]

[profiles.desktop]
packages = ["curl", "niri", "zsh"]

[profiles.cli]
packages = ["curl", "git", "zsh"]

[profiles.development]
packages = ["git", "ShellCheck"]

[profiles.kvm]
detection = "kvm"
packages = ["qemu-guest-agent"]
`

func TestParse(t *testing.T) {
	cfg, err := Parse([]byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Selectable(); strings.Join(got, ",") != "base,cli,desktop,development" {
		t.Errorf("selectable = %v", got)
	}
	if got := cfg.Automatic(); len(got) != 1 || got[0] != "kvm" {
		t.Errorf("automatic = %v", got)
	}
	if err := cfg.ValidateSelection([]string{"base", "kvm"}); err == nil || !strings.Contains(err.Error(), "automatic") {
		t.Errorf("automatic profile accepted: %v", err)
	}
	if err := cfg.ValidateSelection([]string{"base", "nope"}); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Errorf("unknown profile accepted: %v", err)
	}
	if err := cfg.ValidateSelection(nil); err == nil {
		t.Error("empty selection accepted")
	}
}

func TestParseAcceptsUnknownDetection(t *testing.T) {
	// The installer owns the detection keywords. A purely additive upstream
	// profile must not make the whole configuration unreadable here.
	cfg, err := Parse([]byte(`
default_profiles = ["base"]

[profiles.base]
packages = ["jq"]

[profiles.future]
detection = "future-keyword"
packages = ["future-pkg"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Automatic(); strings.Join(got, ",") != "future" {
		t.Errorf("automatic = %v", got)
	}
	if got := cfg.Selectable(); strings.Join(got, ",") != "base" {
		t.Errorf("selectable = %v", got)
	}
	if err := cfg.ValidateSelection([]string{"base", "future"}); err == nil || !strings.Contains(err.Error(), "automatic") {
		t.Errorf("automatic profile accepted: %v", err)
	}
}

func TestParseRejectsBadDefaults(t *testing.T) {
	_, err := Parse([]byte(`default_profiles = ["missing"]
[profiles.base]
packages = []
`))
	if err == nil {
		t.Fatal("unknown default profile accepted")
	}
	_, err = Parse([]byte(`default_profiles = []
[profiles.base]
packages = []
`))
	if err == nil {
		t.Fatal("empty default_profiles accepted")
	}
}

func TestRemovalCandidatesKeepsSharedPackages(t *testing.T) {
	cfg, err := Parse([]byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}

	got, err := cfg.RemovalCandidates([]string{"base", "desktop", "cli"}, []string{"base", "cli"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "niri" {
		t.Errorf("desktop-only removal = %v, want [niri]", got)
	}

	got, err = cfg.RemovalCandidates([]string{"base", "desktop", "cli"}, []string{"base"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "curl,git,niri,zsh" {
		t.Errorf("all removals = %v", got)
	}
}

func TestOverlayRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nlzOS", "config.toml")
	if got, err := ReadOverlay(path); err != nil || got != nil {
		t.Fatalf("missing overlay = %v, %v", got, err)
	}
	if err := WriteOverlay(path, []string{"base", "desktop"}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "base,desktop" {
		t.Errorf("read back %v", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %o", info.Mode().Perm())
	}
	if err := WriteOverlay(path, nil); err == nil {
		t.Error("empty selection written")
	}
}

func TestOverlayRefusesExtraKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("default_profiles = [\"base\"]\nscript_directory = \"scripts\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadOverlay(path); err == nil || !strings.Contains(err.Error(), "only default_profiles") {
		t.Fatalf("extra key accepted: %v", err)
	}
}

func TestOverlayRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.toml")
	if err := os.WriteFile(target, []byte("default_profiles = [\"base\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadOverlay(path); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := WriteOverlay(path, []string{"base"}); err == nil {
		t.Fatal("symlink written through")
	}
}
