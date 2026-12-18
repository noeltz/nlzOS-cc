// Package nlzos reads the nlzOS installer's profile description and manages
// the profile override file the installer merges over its configuration.
package nlzos

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Profile is one profile of the installer's description.
type Profile struct {
	Name      string
	Packages  []string
	Detection string // non-empty for hardware-detected profiles; the installer owns the keyword
}

// Config is the part of the installer description nlzOS-cc needs.
type Config struct {
	DefaultProfiles []string
	Profiles        map[string]Profile
}

// describeSchema is the description version this binary understands.
const describeSchema = 1

// describeOutput is the document `install/main.py --describe` prints.
type describeOutput struct {
	Schema          int                        `json:"schema"`
	DefaultProfiles []string                   `json:"default_profiles"`
	Profiles        map[string]describeProfile `json:"profiles"`
}

type describeProfile struct {
	Packages  []string `json:"packages"`
	Detection string   `json:"detection"`
}

type fileOverlay struct {
	DefaultProfiles []string `toml:"default_profiles"`
}

// parseDescribeOutput builds the configuration from the installer's own
// description. The installer validates its configuration and its detection
// keywords; this side only checks what it needs to render the screen.
func parseDescribeOutput(data []byte) (Config, error) {
	var document describeOutput
	if err := json.Unmarshal(data, &document); err != nil {
		return Config{}, fmt.Errorf("install/main.py --describe: %w", err)
	}
	if document.Schema != describeSchema {
		return Config{}, fmt.Errorf("install/main.py --describe reports schema %d and this nlz understands schema %d; update nlzOS-cc",
			document.Schema, describeSchema)
	}
	if len(document.Profiles) == 0 {
		return Config{}, errors.New("install/main.py --describe lists no profiles")
	}

	cfg := Config{DefaultProfiles: document.DefaultProfiles, Profiles: make(map[string]Profile, len(document.Profiles))}
	for name, profile := range document.Profiles {
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			return Config{}, fmt.Errorf("install/main.py --describe: profile name %q must not be empty or contain whitespace", name)
		}
		cfg.Profiles[name] = Profile{Name: name, Packages: profile.Packages, Detection: profile.Detection}
	}
	if len(cfg.DefaultProfiles) == 0 {
		return Config{}, errors.New("install/main.py --describe: default_profiles must not be empty")
	}
	if err := cfg.validateKnown(cfg.DefaultProfiles); err != nil {
		return Config{}, fmt.Errorf("install/main.py --describe: default_profiles %w", err)
	}
	return cfg, nil
}

func (c Config) validateKnown(names []string) error {
	var unknown []string
	for _, name := range names {
		if _, ok := c.Profiles[name]; !ok {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("reference unknown profiles: %s", strings.Join(unknown, ", "))
	}
	return nil
}

// Selectable returns the profiles a person may choose: hardware-detected
// profiles activate themselves and are never listed.
func (c Config) Selectable() []string {
	names := make([]string, 0, len(c.Profiles))
	for name, profile := range c.Profiles {
		if profile.Detection == "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Automatic returns the profiles activated by hardware detection, sorted.
func (c Config) Automatic() []string {
	var names []string
	for name, profile := range c.Profiles {
		if profile.Detection != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// ValidateSelection checks a selection against the available profiles. It
// refuses automatic profiles because the UI cannot represent them.
func (c Config) ValidateSelection(names []string) error {
	if len(names) == 0 {
		return errors.New("select at least one profile")
	}
	var unknown, automatic []string
	for _, name := range names {
		profile, ok := c.Profiles[name]
		switch {
		case !ok:
			unknown = append(unknown, name)
		case profile.Detection != "":
			automatic = append(automatic, name)
		}
	}
	switch {
	case len(unknown) > 0:
		return fmt.Errorf("selection names unknown profiles: %s", strings.Join(unknown, ", "))
	case len(automatic) > 0:
		return fmt.Errorf("selection names automatic profiles: %s", strings.Join(automatic, ", "))
	}
	return nil
}

// Packages returns the packages a selection requests, in selection order.
func (c Config) Packages(names []string) []string {
	seen := make(map[string]bool)
	var packages []string
	for _, name := range names {
		for _, pkg := range c.Profiles[name].Packages {
			if !seen[pkg] {
				seen[pkg] = true
				packages = append(packages, pkg)
			}
		}
	}
	return packages
}

// RemovalCandidates returns the packages that only the deselected profiles
// requested. A package that a remaining profile still requests is kept, and so
// is one an automatically detected profile requests, because the installer
// activates those alongside the selection.
func (c Config) RemovalCandidates(before, after []string) ([]string, error) {
	if err := c.validateKnown(before); err != nil {
		return nil, err
	}
	if err := c.validateKnown(after); err != nil {
		return nil, err
	}
	keep := make(map[string]bool)
	for _, pkg := range c.Packages(append(append([]string(nil), after...), c.Automatic()...)) {
		keep[pkg] = true
	}
	dropped := make(map[string]bool)
	for _, name := range before {
		if contains(after, name) {
			continue
		}
		for _, pkg := range c.Profiles[name].Packages {
			if !keep[pkg] {
				dropped[pkg] = true
			}
		}
	}
	out := make([]string, 0, len(dropped))
	for pkg := range dropped {
		out = append(out, pkg)
	}
	sort.Strings(out)
	return out, nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// OverlayPath is the profile override the installer merges over its
// configuration. It lives in the sudo caller's home, not in XDG_CONFIG_HOME,
// because sudo can strip that variable.
func OverlayPath() (string, error) {
	dir, _, err := overlayOwner()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".config", "nlzOS", "config.toml"), nil
}

// overlayOwner returns the home directory that owns the override and, when
// nlz runs as root, the uid that has to own the file so the installer accepts
// it. Managing profiles from a root shell without a caller is refused, matching
// the installer's own rule.
func overlayOwner() (string, int, error) {
	if os.Geteuid() == 0 {
		name := os.Getenv("SUDO_USER")
		if name == "" || name == "root" {
			return "", 0, errors.New("cannot manage profiles from a root shell without a sudo caller")
		}
		account, err := user.Lookup(name)
		if err != nil {
			return "", 0, fmt.Errorf("cannot resolve %s: %w", name, err)
		}
		uid, err := strconv.Atoi(account.Uid)
		if err != nil {
			return "", 0, fmt.Errorf("cannot parse the uid of %s: %w", name, err)
		}
		return account.HomeDir, uid, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", 0, fmt.Errorf("cannot locate the home directory for the override: %w", err)
	}
	return home, 0, nil
}

// ReadOverlay returns the profiles selected in path. A missing file is not an
// error and returns nil, letting the caller fall back to the bundled defaults.
func ReadOverlay(path string) ([]string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var overlay fileOverlay
	meta, err := toml.Decode(string(data), &overlay)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return nil, fmt.Errorf("%s: only default_profiles is allowed, found %s", path, strings.Join(keys, ", "))
	}
	if len(overlay.DefaultProfiles) == 0 {
		return nil, fmt.Errorf("%s: default_profiles must not be empty", path)
	}
	return overlay.DefaultProfiles, nil
}

// WriteOverlay replaces path atomically with the given selection. Every
// directory it creates stays owned by the override's owner, and the replaced
// file is flushed before the rename so a crash cannot leave a partial file.
func WriteOverlay(path string, names []string) error {
	if len(names) == 0 {
		return errors.New("cannot write an empty profile selection")
	}
	dir := filepath.Dir(path)
	var created []string
	for _, candidate := range []string{dir, filepath.Dir(dir)} {
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			created = append(created, candidate)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file, not a symlink or directory", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s must be a directory, not a symlink", dir)
	}

	var buf bytes.Buffer
	buf.WriteString("# nlzOS profile override, written by nlzOS-cc.\n")
	buf.WriteString("# The installer merges only default_profiles over its configuration.\n")
	encoder := toml.NewEncoder(&buf)
	if err := encoder.Encode(fileOverlay{DefaultProfiles: names}); err != nil {
		return err
	}

	_, owner, err := overlayOwner()
	if err != nil {
		return err
	}
	if owner != 0 && os.Geteuid() == 0 {
		for _, path := range created {
			if info, err := os.Lstat(path); err == nil && info.IsDir() {
				if err := os.Chown(path, owner, owner); err != nil {
					return err
				}
			}
		}
	}

	temp, err := os.CreateTemp(dir, ".config.toml.*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o644); err != nil {
		temp.Close()
		return err
	}
	if owner != 0 && os.Geteuid() == 0 {
		if err := temp.Chown(owner, owner); err != nil {
			temp.Close()
			return err
		}
	}
	if _, err := temp.Write(buf.Bytes()); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}
