package nlzos

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sampleDescribe matches what `install/main.py --describe` prints: schema 1,
// indent 2, sort_keys=True, trailing newline.
const sampleDescribe = `{
  "default_profiles": [
    "base",
    "desktop",
    "cli"
  ],
  "profiles": {
    "base": {
      "detection": "",
      "packages": [
        "jq",
        "rsync"
      ]
    },
    "cli": {
      "detection": "",
      "packages": [
        "curl",
        "git",
        "zsh"
      ]
    },
    "desktop": {
      "detection": "",
      "packages": [
        "curl",
        "niri",
        "zsh"
      ]
    },
    "development": {
      "detection": "",
      "packages": [
        "git",
        "ShellCheck"
      ]
    },
    "kvm": {
      "detection": "kvm",
      "packages": [
        "qemu-guest-agent"
      ]
    }
  },
  "schema": 1
}
`

func TestParseDescribeOutput(t *testing.T) {
	cfg, err := parseDescribeOutput([]byte(sampleDescribe))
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

func TestParseDescribeOutputAcceptsUnknownDetection(t *testing.T) {
	// The installer owns the detection keywords. A purely additive upstream
	// profile must not make the whole description unreadable here.
	cfg, err := parseDescribeOutput([]byte(`{
  "default_profiles": ["base"],
  "profiles": {
    "base": {"detection": "", "packages": ["jq"]},
    "future": {"detection": "future-keyword", "packages": ["future-pkg"]}
  },
  "schema": 1
}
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

func TestParseDescribeOutputRefuses(t *testing.T) {
	cases := []struct {
		name     string
		document string
		want     string
	}{
		{
			name:     "future schema",
			document: `{"schema": 2, "default_profiles": ["base"], "profiles": {"base": {"detection": "", "packages": []}}}`,
			want:     "schema 2",
		},
		{
			name:     "no schema",
			document: `{"default_profiles": ["base"], "profiles": {"base": {"detection": "", "packages": []}}}`,
			want:     "schema 0",
		},
		{
			name:     "garbage",
			document: "not json\n",
			want:     "--describe",
		},
		{
			name:     "no profiles",
			document: `{"schema": 1, "default_profiles": ["base"], "profiles": {}}`,
			want:     "no profiles",
		},
		{
			name:     "unknown default",
			document: `{"schema": 1, "default_profiles": ["missing"], "profiles": {"base": {"detection": "", "packages": []}}}`,
			want:     "unknown profiles: missing",
		},
		{
			name:     "empty defaults",
			document: `{"schema": 1, "default_profiles": [], "profiles": {"base": {"detection": "", "packages": []}}}`,
			want:     "default_profiles must not be empty",
		},
		{
			name:     "blank profile name",
			document: `{"schema": 1, "default_profiles": ["base"], "profiles": {"base": {"detection": "", "packages": []}, "a b": {"detection": "", "packages": []}}}`,
			want:     "must not be empty or contain whitespace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseDescribeOutput([]byte(tc.document))
			if err == nil {
				t.Fatalf("document accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want %q", err, tc.want)
			}
		})
	}

	_, err := parseDescribeOutput([]byte(`{"schema": 2, "default_profiles": ["base"], "profiles": {"base": {"detection": "", "packages": []}}}`))
	if err == nil || !strings.Contains(err.Error(), "update nlzOS-cc") {
		t.Errorf("future schema does not suggest updating nlzOS-cc: %v", err)
	}
}

func TestRemovalCandidatesKeepsSharedPackages(t *testing.T) {
	cfg, err := parseDescribeOutput([]byte(sampleDescribe))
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
