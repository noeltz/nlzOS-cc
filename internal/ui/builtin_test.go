package ui

import (
	"strings"
	"testing"

	"github.com/noeltz/nlzOS-cc/internal/plugin"
)

// The built-in row must render even when no shell plugin is installed; it used
// to return an empty menu because the list stopped at the first built-in.
func TestMenuShowsBuiltinWithNoPlugins(t *testing.T) {
	m := newModel(withBuiltins(nil), "/nonexistent")
	rows := m.menuRows(80)
	if len(rows) == 0 {
		t.Fatal("menu is empty with only the built-in entry")
	}
	found := false
	for _, r := range rows {
		if strings.Contains(r.text, "nlzOS Profiles") {
			found = true
		}
	}
	if !found {
		t.Fatalf("built-in row missing from menu: %+v", rows)
	}
}

func TestMenuKeepsShellPluginsBesideBuiltin(t *testing.T) {
	m := newModel(withBuiltins([]plugin.Plugin{{
		Slug: "health-check", Name: "System Health Check",
		Category: "Diagnostics", RequiresRoot: true, Executable: true,
	}}), "/plugins")
	rows := m.menuRows(80)
	var text []string
	for _, r := range rows {
		text = append(text, r.text)
	}
	joined := strings.Join(text, "\n")
	for _, want := range []string{"System Health Check", "nlzOS Profiles"} {
		if !strings.Contains(joined, want) {
			t.Errorf("menu lacks %q:\n%s", want, joined)
		}
	}
}
