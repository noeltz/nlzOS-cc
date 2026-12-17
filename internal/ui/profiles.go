package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/noeltz/nlzOS-cc/internal/nlzos"
	"github.com/noeltz/nlzOS-cc/internal/plugin"
)

const (
	screenList = iota
	screenProfiles
)

// profileAction is the host-changing step waiting behind a sudo password.
type profileAction int

const (
	actionNone profileAction = iota
	actionInstall
	actionRemove
)

// profilesState is the built-in Profiles screen. It owns the downloaded
// installer snapshot until the screen closes.
type profilesState struct {
	seq      int
	loading  bool
	err      error
	cfg      nlzos.Config
	snap     *nlzos.Snapshot
	names    []string // selectable profiles, sorted
	selected map[string]bool
	baseline []string // selection as last loaded or applied
	cursor   int

	applying    bool
	beforeApply []string
	confirm     bool
	removals    []string

	warning      string
	pending      []string        // selection handed to the installer
	preinstalled map[string]bool // candidates already installed before the run
	ctx          context.Context
	cancel       context.CancelFunc

	status      string
	statusStyle lipgloss.Style
}

type snapshotMsg struct {
	seq       int
	snap      *nlzos.Snapshot
	cfg       nlzos.Config
	selection []string
	warning   string
	err       error
}

type installerMsg struct{ err error }
type removalMsg struct{ err error }

type removalsMsg struct {
	seq      int
	packages []string
	err      error
}

// openProfiles downloads a fresh installer snapshot so the profile list and
// the installer that runs come from the same revision.
func (m *model) openProfiles() tea.Cmd {
	m.closeSnapshot()
	m.screen = screenProfiles
	m.profileSeq++
	seq := m.profileSeq
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.prof = profilesState{
		seq:         seq,
		loading:     true,
		selected:    map[string]bool{},
		ctx:         ctx,
		cancel:      cancel,
		status:      "downloading the latest nlzOS installer…",
		statusStyle: warnStyle,
	}
	return m.fetchProfiles()
}

// fetchProfiles loads the installer inside the screen's context, so leaving the
// screen or quitting stops the download and removes a half-extracted tree.
func (m *model) fetchProfiles() tea.Cmd {
	seq, ctx := m.prof.seq, m.prof.ctx
	return func() tea.Msg {
		snapshot, config, selection, warning, err := nlzos.Load(ctx)
		return snapshotMsg{seq: seq, snap: snapshot, cfg: config, selection: selection, warning: warning, err: err}
	}
}

// reloadProfiles retries after a failed download.
func (m *model) reloadProfiles() tea.Cmd {
	if m.prof.cancel != nil {
		m.prof.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.prof.ctx, m.prof.cancel = ctx, cancel
	m.prof.loading, m.prof.err = true, nil
	m.profileSeq++
	m.prof.seq = m.profileSeq
	m.prof.status, m.prof.statusStyle = "downloading the latest nlzOS installer…", warnStyle
	return m.fetchProfiles()
}

func (m *model) closeProfiles() {
	m.screen = screenList
	m.profileSeq++
	if m.prof.cancel != nil {
		m.prof.cancel()
	}
	m.closeSnapshot()
	m.prof = profilesState{selected: map[string]bool{}}
}

func (m *model) closeSnapshot() {
	if m.prof.snap != nil {
		m.prof.snap.Close()
		m.prof.snap = nil
	}
}

func (m *model) handleSnapshot(msg snapshotMsg) tea.Cmd {
	if msg.seq != m.prof.seq {
		if msg.snap != nil {
			msg.snap.Close()
		}
		return nil
	}
	m.prof.loading = false
	if msg.err != nil {
		m.prof.err = msg.err
		m.prof.status, m.prof.statusStyle = "cannot load the installer configuration", failStyle
		return nil
	}
	m.prof.snap = msg.snap
	m.prof.cfg = msg.cfg
	m.prof.warning = msg.warning
	m.prof.names = msg.cfg.Selectable()
	m.prof.selected = make(map[string]bool, len(msg.selection))
	for _, name := range msg.selection {
		m.prof.selected[name] = true
	}
	m.prof.baseline = append([]string(nil), msg.selection...)
	m.prof.cursor = 0
	m.prof.err = nil
	m.prof.status = fmt.Sprintf("%d profiles · %d selected", len(m.prof.names), len(msg.selection))
	m.prof.statusStyle = hintStyle
	return nil
}

func (m model) selectedProfiles() []string {
	var names []string
	for _, name := range m.prof.names {
		if m.prof.selected[name] {
			names = append(names, name)
		}
	}
	return names
}

func (m model) profilesDirty() bool {
	before := make(map[string]bool, len(m.prof.baseline))
	for _, name := range m.prof.baseline {
		before[name] = true
	}
	if len(before) != len(m.selectedProfiles()) {
		return true
	}
	for _, name := range m.selectedProfiles() {
		if !before[name] {
			return true
		}
	}
	return false
}

func (m *model) handleProfilesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.prof.confirm {
		switch msg.String() {
		case "y", "Y", "enter":
			m.prof.confirm = false
			return m, m.startProfileAction(actionRemove)
		case "n", "N", "esc", "q":
			m.prof.confirm = false
			m.prof.removals = nil
			m.prof.status, m.prof.statusStyle = "removal skipped · packages are still installed", hintStyle
			return m, nil
		}
		return m, nil
	}
	if m.prof.applying {
		return m, nil
	}

	switch msg.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "esc":
		m.closeProfiles()
	case "up", "k":
		m.moveProfile(-1)
	case "down", "j":
		m.moveProfile(1)
	case "pgup":
		m.moveProfile(-5)
	case "pgdown":
		m.moveProfile(5)
	case "home":
		m.prof.cursor = 0
	case "end":
		m.prof.cursor = max(0, len(m.prof.names)-1)
	case " ", "enter":
		m.toggleProfile()
	case "a":
		return m, m.applyProfiles()
	case "r":
		if m.prof.err != nil {
			return m, m.reloadProfiles()
		}
	}
	return m, nil
}

func (m *model) moveProfile(delta int) {
	if len(m.prof.names) == 0 {
		return
	}
	m.prof.cursor += delta
	if m.prof.cursor > len(m.prof.names)-1 {
		m.prof.cursor = len(m.prof.names) - 1
	}
	if m.prof.cursor < 0 {
		m.prof.cursor = 0
	}
}

func (m *model) toggleProfile() {
	if m.prof.cursor < 0 || m.prof.cursor >= len(m.prof.names) {
		return
	}
	name := m.prof.names[m.prof.cursor]
	if name == "base" {
		m.prof.status, m.prof.statusStyle = "base is required and cannot be deselected", warnStyle
		return
	}
	m.prof.selected[name] = !m.prof.selected[name]
	if m.prof.selected[name] {
		m.prof.status, m.prof.statusStyle = name+" selected", hintStyle
	} else {
		m.prof.status, m.prof.statusStyle = name+" deselected", hintStyle
	}
}

// applyProfiles saves the override first, then hands the terminal to the
// installer. A failure leaves the selection in place for the next run.
func (m *model) applyProfiles() tea.Cmd {
	if m.prof.loading || m.prof.err != nil || m.prof.snap == nil {
		return nil
	}
	current := m.selectedProfiles()
	if err := m.prof.cfg.ValidateSelection(current); err != nil {
		m.prof.status, m.prof.statusStyle = err.Error(), failStyle
		return nil
	}
	if !m.profilesDirty() {
		m.prof.status, m.prof.statusStyle = "no changes to apply", hintStyle
		return nil
	}
	path, err := nlzos.OverlayPath()
	if err != nil {
		m.prof.status, m.prof.statusStyle = err.Error(), failStyle
		return nil
	}
	if err := nlzos.WriteOverlay(path, current); err != nil {
		m.prof.status, m.prof.statusStyle = "cannot save the profile override: "+err.Error(), failStyle
		return nil
	}
	m.prof.beforeApply = append([]string(nil), m.prof.baseline...)
	m.prof.pending = append([]string(nil), current...)
	m.prof.preinstalled = nil
	if dropped, err := m.prof.cfg.RemovalCandidates(m.prof.beforeApply, current); err == nil && len(dropped) > 0 {
		// Remember what was already on the machine, so the post-install offer
		// names only packages this run added.
		if installed, err := nlzos.Installed(dropped); err == nil {
			m.prof.preinstalled = installed
		}
	}
	m.prof.status, m.prof.statusStyle = "selection saved to "+path, okStyle
	return m.startProfileAction(actionInstall)
}

// startProfileAction authenticates sudo through the shared overlay, then runs
// the host-changing step; the terminal is handed over only after that.
func (m *model) startProfileAction(action profileAction) tea.Cmd {
	if os.Geteuid() == 0 || sudoCached() {
		return m.runProfileAction(action)
	}
	m.profileAction = action
	m.openModal(false, "Password for "+user()+":")
	m.note("sudo password needed", warnStyle)
	return nil
}

func (m *model) runProfileAction(action profileAction) tea.Cmd {
	m.profileAction = actionNone
	switch action {
	case actionInstall:
		if m.prof.snap == nil {
			return nil
		}
		m.prof.applying = true
		m.prof.status, m.prof.statusStyle = "running the nlzOS installer on the terminal…", warnStyle
		script := m.prof.snap.Script
		return tea.ExecProcess(
			runAsRoot("/bin/bash", script),
			func(err error) tea.Msg { return installerMsg{err: err} },
		)
	case actionRemove:
		if len(m.prof.removals) == 0 {
			return nil
		}
		m.prof.applying = true
		m.prof.status, m.prof.statusStyle = "removing packages on the terminal…", warnStyle
		args := append([]string{"remove"}, m.prof.removals...)
		return tea.ExecProcess(
			runAsRoot("/usr/bin/zypper", args...),
			func(err error) tea.Msg { return removalMsg{err: err} },
		)
	}
	return nil
}

func (m *model) handleInstaller(msg installerMsg) tea.Cmd {
	m.prof.applying = false
	if msg.err != nil {
		// Keep the baseline where it was, so pressing a again retries instead
		// of reporting "no changes to apply".
		m.prof.status, m.prof.statusStyle = "installer failed · "+exitSummary(msg.err)+" · selection kept, try again", failStyle
		return nil
	}
	m.prof.baseline = append([]string(nil), m.prof.pending...)
	m.prof.status, m.prof.statusStyle = "installer finished · checking for packages to remove", okStyle
	return computeRemovals(m.prof.seq, m.prof.cfg, m.prof.beforeApply, m.prof.pending, m.prof.preinstalled)
}

// runAsRoot builds a host-changing command the way plugin.Sudo does: the
// password is already validated, so sudo never prompts again, and a root shell
// needs no sudo at all.
func runAsRoot(program string, args ...string) *exec.Cmd {
	if os.Geteuid() == 0 {
		return exec.Command(program, args...)
	}
	return exec.Command(plugin.SudoPath, append([]string{"-n", "--", program}, args...)...)
}

// computeRemovals proposes the packages the installer just added for profiles
// that are no longer selected. Packages that were already installed before the
// run are never proposed.
func computeRemovals(seq int, cfg nlzos.Config, before, after []string, preinstalled map[string]bool) tea.Cmd {
	return func() tea.Msg {
		packages, err := cfg.RemovalCandidates(before, after)
		if err != nil || len(packages) == 0 {
			return removalsMsg{seq: seq, err: err}
		}
		installed, err := nlzos.Installed(packages)
		if err != nil {
			return removalsMsg{seq: seq, err: err}
		}
		var present []string
		for _, pkg := range packages {
			if installed[pkg] && !preinstalled[pkg] {
				present = append(present, pkg)
			}
		}
		return removalsMsg{seq: seq, packages: present}
	}
}

func (m *model) handleRemovals(msg removalsMsg) tea.Cmd {
	if msg.seq != m.prof.seq {
		return nil
	}
	if msg.err != nil {
		m.prof.status, m.prof.statusStyle = "cannot work out which packages to remove: "+msg.err.Error(), warnStyle
		return nil
	}
	if len(msg.packages) == 0 {
		m.prof.status, m.prof.statusStyle = "installer finished · nothing to remove", okStyle
		return nil
	}
	m.prof.removals = msg.packages
	m.prof.confirm = true
	m.prof.status = fmt.Sprintf("installer finished · %d packages are no longer selected", len(msg.packages))
	m.prof.statusStyle = warnStyle
	return nil
}

func (m *model) handleRemoval(msg removalMsg) tea.Cmd {
	m.prof.applying = false
	if msg.err != nil {
		m.prof.status, m.prof.statusStyle = "removal stopped · "+exitSummary(msg.err), failStyle
		return nil
	}
	m.prof.removals = nil
	m.prof.status, m.prof.statusStyle = "removal finished", okStyle
	return nil
}

// note sets the status line of the active screen.
func (m *model) note(message string, style lipgloss.Style) {
	if m.screen == screenProfiles {
		m.prof.status, m.prof.statusStyle = message, style
		return
	}
	m.status, m.statusStyle = message, style
}

// plural renders "1 plugin" or "7 plugins".
func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func exitSummary(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Sprintf("exit %d", exit.ExitCode())
	}
	return err.Error()
}

// profilesBody is the full-screen content of the Profiles pane.
func (m model) profilesBody(width, height int) string {
	if m.prof.loading {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center,
			warnStyle.Render("Downloading the latest nlzOS installer…"))
	}
	if m.prof.err != nil {
		lines := []string{
			failStyle.Render("Cannot load the nlzOS installer"),
			"",
			truncate(m.prof.err.Error(), width),
			"",
			hintStyle.Render("r retry · esc back"),
		}
		for i := range lines {
			lines[i] = truncate(lines[i], width)
		}
		return strings.Join(lines, "\n")
	}
	if m.prof.confirm {
		return m.removalBody(width, height)
	}

	var lines []string
	lines = append(lines,
		titleStyle.Render(fmt.Sprintf("nlzOS installer profiles · %d selected", len(m.selectedProfiles()))),
		hintStyle.Render("Only profiles without hardware detection are listed; detected profiles activate themselves."),
		"",
	)
	if m.prof.warning != "" {
		lines = append(lines, warnStyle.Render(truncate(m.prof.warning, width)))
	}

	// Window the list so a short terminal never pushes the footer off screen.
	perPage := height - len(lines) - 5
	if perPage < 3 {
		perPage = 3
	}
	start := 0
	if m.prof.cursor >= perPage {
		start = m.prof.cursor - perPage + 1
	}
	end := min(len(m.prof.names), start+perPage)
	if start > 0 {
		lines = append(lines, hintStyle.Render(fmt.Sprintf("  … %d more above", start)))
	}
	for i := start; i < end; i++ {
		name := m.prof.names[i]
		profile := m.prof.cfg.Profiles[name]
		checked := " "
		if m.prof.selected[name] {
			checked = "x"
		}
		suffix := plural(len(profile.Packages), "package")
		if name == "base" {
			suffix += " · required"
		}
		line := fmt.Sprintf("[%s] %-14s %s", checked, name, suffix)
		if i == m.prof.cursor {
			line = "▌ " + line
		} else {
			line = "  " + line
		}
		style := itemTitle
		if i == m.prof.cursor {
			style = itemSelected
		}
		lines = append(lines, style.Render(truncate(line, width)))
	}
	if end < len(m.prof.names) {
		lines = append(lines, hintStyle.Render(fmt.Sprintf("  … %d more below", len(m.prof.names)-end)))
	}
	if automatic := m.prof.cfg.Automatic(); len(automatic) > 0 {
		lines = append(lines, "", hintStyle.Render(truncate("Automatic profiles: "+strings.Join(automatic, ", "), width)))
	}
	lines = append(lines, "", hintStyle.Render(truncate("Saved to the profile override the installer merges over its configuration.", width)))
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}

func (m model) removalBody(width, height int) string {
	lines := []string{
		titleStyle.Render("Remove packages that only the deselected profiles requested?"),
		"",
	}
	limit := height - 6
	if limit < 1 {
		limit = 1
	}
	for i, pkg := range m.prof.removals {
		if i >= limit {
			lines = append(lines, hintStyle.Render(fmt.Sprintf("  … and %d more", len(m.prof.removals)-limit)))
			break
		}
		lines = append(lines, "  - "+pkg)
	}
	lines = append(lines,
		"",
		warnStyle.Render("Zypper shows its own proposal and asks again on the terminal."),
		hintStyle.Render("y remove · n skip"),
	)
	for i := range lines {
		lines[i] = truncate(lines[i], width)
	}
	return strings.Join(lines, "\n")
}

func (m model) profilesFooter() string {
	hint := "space toggle · a apply · esc back · q quit"
	switch {
	case m.prof.confirm:
		hint = "y remove · n skip"
	case m.prof.loading:
		hint = "esc cancel"
	case m.prof.applying:
		hint = "waiting for the terminal"
	}
	return m.composeFooter(m.prof.status, m.prof.statusStyle, hint)
}
