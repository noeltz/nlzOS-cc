// Package plugin discovers shell plugins and reads their header metadata.
package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Plugin is one shell script found in a plugin directory.
type Plugin struct {
	Slug         string // file name without .sh and numeric prefix
	Name         string // display name, defaults to the slug
	Description  string
	Category     string
	Path         string
	RequiresRoot bool
	Prompt       string // label of the argument the TUI asks for before running
	Interactive  bool   // runs on the terminal, with the TUI suspended
	Executable   bool
	Builtin      string // menu action implemented by nlz itself; empty for shell plugins
}

// DefaultDir is $XDG_CONFIG_HOME/nlz/plugins, falling back to ~/.config.
func DefaultDir() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "nlz", "plugins")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "nlz", "plugins")
	}
	return filepath.Join(home, ".config", "nlz", "plugins")
}

// Dir resolves the plugin directory, using override when it is set.
func Dir(override string) string {
	if override != "" {
		return override
	}
	return DefaultDir()
}

// Load reads every *.sh file in dir, sorted by category then file name. Header metadata is
// optional; a script without headers still shows up under its file name.
func Load(dir string) ([]Plugin, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("plugin directory not found: %s (create it with *.sh plugins, or pass --plugin-dir)", dir)
		}
		return nil, err
	}

	var plugins []Plugin
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sh") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Stat(path)
		switch {
		case err != nil:
			return nil, err
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file", path)
		}
		plugins = append(plugins, read(path))
	}
	sort.Slice(plugins, func(i, j int) bool {
		if plugins[i].Category != plugins[j].Category {
			return plugins[i].Category < plugins[j].Category
		}
		return plugins[i].Path < plugins[j].Path
	})
	return plugins, nil
}

func read(path string) Plugin {
	file := filepath.Base(path)
	p := Plugin{
		Slug:       slug(file),
		Name:       humanize(file),
		Category:   "General",
		Path:       path,
		Executable: isExecutable(path),
	}
	for _, line := range header(path) {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "name":
			p.Name = value
		case "description":
			p.Description = value
		case "category":
			p.Category = value
		case "requires-root":
			p.RequiresRoot = strings.EqualFold(value, "true")
		case "prompt":
			p.Prompt = value
		case "interactive":
			p.Interactive = strings.EqualFold(value, "true")
		}
	}
	return p
}

// header returns the values of the leading "# nlz: key=value" lines.
func header(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var values []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "# nlz:"):
			values = append(values, strings.TrimPrefix(line, "# nlz:"))
		case line != "" && !strings.HasPrefix(line, "#"):
			return values // metadata lives in the leading comment block
		}
	}
	return values
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().Perm()&0o111 != 0
}

// slug strips .sh and a leading "NN-" ordering prefix.
func slug(file string) string {
	name := strings.TrimSuffix(file, ".sh")
	trimmed := strings.TrimLeft(name, "0123456789")
	if trimmed != name && strings.HasPrefix(trimmed, "-") {
		name = strings.TrimPrefix(trimmed, "-")
	}
	return name
}

func humanize(file string) string {
	words := strings.Split(strings.ReplaceAll(slug(file), "-", " "), " ")
	out := make([]string, 0, len(words))
	for _, word := range words {
		if word == "" {
			continue
		}
		first := []rune(word)
		out = append(out, strings.ToUpper(string(first[0]))+string(first[1:]))
	}
	if len(out) == 0 {
		return slug(file)
	}
	return strings.Join(out, " ")
}

// Resolve finds a plugin by slug, file name or display name. It prefers an
// exact slug match, then a file name match, and refuses ambiguous queries.
func Resolve(plugins []Plugin, query string) (Plugin, error) {
	if query == "" {
		return Plugin{}, errors.New("no plugin given")
	}
	lower := strings.ToLower(query)
	for _, match := range []func(p Plugin) bool{
		func(p Plugin) bool { return strings.EqualFold(p.Slug, query) },
		func(p Plugin) bool { return strings.EqualFold(filepath.Base(p.Path), query) },
		func(p Plugin) bool { return strings.ToLower(p.Name) == lower },
	} {
		var found []Plugin
		for _, p := range plugins {
			if match(p) {
				found = append(found, p)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			var names []string
			for _, p := range found {
				names = append(names, p.Slug)
			}
			return Plugin{}, fmt.Errorf("ambiguous plugin %q: %s", query, strings.Join(names, ", "))
		}
	}
	return Plugin{}, fmt.Errorf("unknown plugin %q (try nlz list)", query)
}

// SudoPath is sudo by absolute path: resolving it through PATH would let a
// planted "sudo" receive the password typed for the real one.
const SudoPath = "/usr/bin/sudo"

// Sudo returns the program and arguments used to run the plugin. Root-only or
// forced-root plugins are wrapped in `sudo -n` for non-root callers, because the
// password was already collected and validated through `sudo -S -v`.
func (p Plugin) Sudo(args []string, forceRoot bool) (string, []string) {
	if !(p.RequiresRoot || forceRoot) || os.Geteuid() == 0 {
		return p.Path, args
	}
	return SudoPath, append([]string{"-n", "--", p.Path}, args...)
}
