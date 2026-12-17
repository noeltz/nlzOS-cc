package plugin

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, name, body string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadReadsHeader(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "10-health-check.sh", "#!/bin/bash\n# nlz: name=System Health\n# nlz: category=Diagnostics\n# nlz: requires-root=true\n# nlz: prompt=Repo: user/repo\necho ok\n", 0o755)
	write(t, dir, "notes.txt", "ignored", 0o644)
	write(t, dir, "20-plain.sh", "#!/bin/bash\necho hi\n", 0o644)

	plugins, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(plugins) != 2 {
		t.Fatalf("got %d plugins, want 2", len(plugins))
	}

	health := plugins[0]
	if health.Slug != "health-check" || health.Name != "System Health" {
		t.Errorf("slug/name = %q/%q", health.Slug, health.Name)
	}
	if health.Category != "Diagnostics" || !health.RequiresRoot || !health.Executable {
		t.Errorf("metadata = %+v", health)
	}
	if health.Prompt != "Repo: user/repo" {
		t.Errorf("prompt = %q", health.Prompt)
	}

	plain := plugins[1]
	if plain.Slug != "plain" || plain.Name != "Plain" || plain.Category != "General" {
		t.Errorf("defaults = %+v", plain)
	}
	if plain.Executable {
		t.Error("20-plain.sh should not be executable")
	}
}

func TestLoadMissingDir(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}

func TestResolve(t *testing.T) {
	snapper := Plugin{Slug: "snapper-list", Name: "Snapper List", Path: "/p/20-snapper-list.sh"}
	health := Plugin{Slug: "health-check", Name: "Health Check", Path: "/p/10-health-check.sh"}
	plugins := []Plugin{health, snapper}

	for _, query := range []string{"snapper-list", "20-snapper-list.sh", "Snapper List"} {
		got, err := Resolve(plugins, query)
		if err != nil || got.Slug != "snapper-list" {
			t.Errorf("Resolve(%q) = %v, %v", query, got.Slug, err)
		}
	}

	if _, err := Resolve(plugins, "missing"); err == nil {
		t.Error("expected an error for an unknown plugin")
	}
	if _, err := Resolve([]Plugin{{Slug: "a", Name: "Same"}, {Slug: "b", Name: "same"}}, "same"); err == nil {
		t.Error("expected an error for an ambiguous name")
	}
}
