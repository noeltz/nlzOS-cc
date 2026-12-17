// Package ui implements the interactive split-pane TUI.
package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/noeltz/nlzOS-cc/internal/plugin"
	"github.com/noeltz/nlzOS-cc/internal/runner"
)

const maxLines = 2000

var (
	titleStyle   = lipgloss.NewStyle().Bold(true)
	hintStyle    = lipgloss.NewStyle().Faint(true)
	paneStyle    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder())
	focusedStyle = paneStyle.BorderForeground(lipgloss.Color("62"))
	okStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	failStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	warnStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	errLineStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))

	bannerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))

	itemTitle     = lipgloss.NewStyle().Bold(true)
	itemSelected  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("62"))
	itemMeta      = lipgloss.NewStyle().Faint(true)
	itemMetaFocus = lipgloss.NewStyle()
)

type streamMsg struct {
	line runner.Line
	done bool
	err  error
}

// terminalMsg reports that a plugin handed the terminal back to the TUI.
type terminalMsg struct {
	slug string
	err  error
}

// sudoMsg reports the outcome of the in-TUI sudo authentication.
type sudoMsg struct {
	err    error
	detail string
}

// row is one rendered line of the menu: an entry line, a category heading, or
// the gap that separates two categories.
type row struct {
	text  string
	style lipgloss.Style
	item  int // index in m.shown, -1 outside an entry
}

// menuRows lays the visible plugins out: a category heading opens a group, the
// entries of a group follow each other without a gap, and one blank line plus
// the heading separate two groups.
func (m model) menuRows(width int) []row {
	var rows []row
	prev := ""
	for i, p := range m.shown {
		if p.Category != prev {
			if i > 0 {
				rows = append(rows, row{item: -1})
			}
			heading := p.Category + " " + fmt.Sprint(m.count(p.Category))
			rows = append(rows, row{text: heading, style: titleStyle, item: -1})
			prev = p.Category
		}

		mark := ""
		if p.RequiresRoot {
			mark = " · root"
		}
		if p.Builtin != "" {
			return nil
		}
		if !p.Executable {
			mark += " · noexec"
		}
		title, style, meta := "  "+truncate(p.Name, width-2-lipgloss.Width(mark))+mark, itemTitle, itemMeta
		if i == m.cursor {
			title, style, meta = "▌ "+truncate(p.Name, width-2-lipgloss.Width(mark))+mark, itemSelected, itemMetaFocus
		}
		rows = append(rows, row{text: title, style: style, item: i})

		desc := p.Description
		if desc == "" {
			desc = "run " + p.Slug
		}
		lines := wrap(desc, width-2)
		if len(lines) > 2 {
			lines = []string{lines[0], truncate(strings.Join(lines[1:], " "), width-2)}
		}
		for _, line := range lines {
			rows = append(rows, row{text: "  " + line, style: meta, item: i})
		}
	}
	return rows
}

// count reports how many visible plugins a category has.
func (m model) count(category string) int {
	n := 0
	for _, p := range m.shown {
		if p.Category == category {
			n++
		}
	}
	return n
}

// block returns the first and last row of an entry, or -1 when it is not shown.
func block(rows []row, item int) (start, end int) {
	start, end = -1, -1
	for i, r := range rows {
		if r.item == item {
			if start < 0 {
				start = i
			}
			end = i
		}
	}
	return start, end
}

// menu renders the window of rows that keeps the selected entry visible.
func (m model) menu(width, height int) string {
	rows := m.menuRows(width)
	if len(rows) == 0 {
		if len(m.plugins) == 0 {
			return hintStyle.Render(truncate("no plugins in "+m.dir, width))
		}
		return hintStyle.Render(truncate("nothing matches \""+m.filter+"\"", width))
	}
	offset := m.offset
	if offset > len(rows)-height {
		offset = len(rows) - height
	}
	if offset < 0 {
		offset = 0
	}
	end := offset + height
	if end > len(rows) {
		end = len(rows)
	}
	out := make([]string, 0, height)
	for _, r := range rows[offset:end] {
		out = append(out, r.style.Render(truncate(r.text, width)))
	}
	for len(out) < height {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

type model struct {
	dir       string
	plugins   []plugin.Plugin // sorted by category then file name
	shown     []plugin.Plugin // what the filter leaves of plugins
	cursor    int
	offset    int // first menu row on screen
	filter    string
	searching bool
	vp        viewport.Model
	out       []runner.Line
	w, h      int
	focus     int // 0 = plugin list, 1 = output

	follow      bool
	running     bool
	current     string
	cancel      context.CancelFunc
	events      chan streamMsg
	done        chan struct{}
	pending     *plugin.Plugin
	pendingRoot bool
	pendingArg  string
	modal       bool // the one-line input is open
	argMode     bool // it asks for an argument instead of the sudo password
	modalLabel  string
	input       textinput.Model

	ran bool

	screen        int
	prof          profilesState
	profileSeq    int
	profileAction profileAction

	status      string
	statusStyle lipgloss.Style
	started     time.Time
}

// Run starts the TUI and returns once the user quits.
func Run(plugins []plugin.Plugin, dir string) error {
	plugins = withBuiltins(plugins)
	_, err := tea.NewProgram(newModel(plugins, dir), tea.WithAltScreen()).Run()
	return err
}

func newModel(plugins []plugin.Plugin, dir string) model {
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = 256

	m := model{
		dir:         dir,
		plugins:     plugins,
		input:       in,
		vp:          viewport.New(0, 0),
		follow:      true,
		status:      "ready · " + plural(len(plugins), "plugin"),
		statusStyle: hintStyle,
	}
	m.applyFilter()
	m.resize()
	return m
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.resize()
		return m, nil

	case terminalMsg:
		code := 0
		var exit *exec.ExitError
		if errors.As(msg.err, &exit) {
			code = exit.ExitCode()
		} else if msg.err != nil {
			code = 1
		}
		m.status, m.statusStyle = fmt.Sprintf("%s finished on the terminal · exit %d", msg.slug, code), hintStyle
		m.append(runner.Line{Text: fmt.Sprintf("%s ran on the terminal · exit %d", msg.slug, code), IsErr: code != 0})
		return m, nil

	case sudoMsg:
		if msg.err != nil {
			m.openModal(false, "Password for "+user()+":")
			m.status, m.statusStyle = "sudo: "+firstLine(msg.detail, msg.err), failStyle
			return m, nil
		}
		if m.screen == screenProfiles && m.profileAction != actionNone {
			cmd := m.runProfileAction(m.profileAction)
			return m, cmd
		}
		p := m.pending
		if p == nil {
			return m, nil
		}
		m.pending = nil
		return m, m.exec(*p, m.pendingRoot, m.pendingArg)

	case streamMsg:
		// Take everything already queued before re-rendering: a plugin that
		// prints thousands of lines must not cost one full rebuild per line.
		for {
			if msg.done {
				m.finish(msg.err)
				return m, nil
			}
			m.out = append(m.out, msg.line)
			select {
			case msg = <-m.events:
			default:
				m.trim()
				m.rebuild()
				return m, waitFor(m.events)
			}
		}

	case tea.KeyMsg:
		return m.handleKey(msg)

	case snapshotMsg:
		cmd := m.handleSnapshot(msg)
		return m, cmd

	case installerMsg:
		cmd := m.handleInstaller(msg)
		return m, cmd

	case removalsMsg:
		cmd := m.handleRemovals(msg)
		return m, cmd

	case removalMsg:
		cmd := m.handleRemoval(msg)
		return m, cmd
	}

	if m.focus == 1 {
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		m.follow = m.vp.AtBottom()
		return m, cmd
	}
	return m, nil
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.modal {
		return m.handleModalKey(msg)
	}
	if m.searching {
		return m.handleFilterKey(msg)
	}
	if m.screen == screenProfiles {
		return m.handleProfilesKey(msg)
	}

	switch msg.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "esc":
		switch {
		case m.running:
			m.stop()
		case m.focus == 1:
			m.focus = 0
		case m.filter != "":
			m.filter = ""
			m.applyFilter()
		}
		return m, nil
	case "tab":
		m.focus = 1 - m.focus
		return m, nil
	case "/":
		if m.focus == 0 {
			m.searching = true
		}
		return m, nil
	}

	if m.focus == 1 {
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		m.follow = m.vp.AtBottom()
		return m, cmd
	}

	switch msg.String() {
	case "enter":
		if !m.running {
			if p, ok := m.selected(); ok && p.Builtin != "" {
				return m, m.openProfiles()
			}
			cmd := m.start(false)
			return m, cmd
		}
	case "ctrl+r":
		if !m.running {
			if p, ok := m.selected(); ok && p.Builtin != "" {
				m.status, m.statusStyle = "nlzOS Profiles runs the installer itself and needs no root here", hintStyle
				return m, nil
			}
			cmd := m.start(true)
			return m, cmd
		}
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-5)
	case "pgdown":
		m.move(5)
	case "home":
		m.move(-len(m.shown))
	case "end":
		m.move(len(m.shown))
	}
	return m, nil
}

// quit stops a running plugin before leaving, so no child stays behind.
func (m model) quit() (tea.Model, tea.Cmd) {
	if m.prof.cancel != nil {
		m.prof.cancel()
	}
	m.closeSnapshot()
	if m.running {
		m.stop()
		// Give the runner a moment to terminate the plugin's process group.
		select {
		case <-m.done:
		case <-time.After(3 * time.Second):
		}
	}
	return m, tea.Quit
}

// handleFilterKey types into the filter, moves the selection with the arrows,
// and runs the selection on enter, the way fzf does it.
func (m model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m.quit()
	case tea.KeyEsc:
		m.searching = false
		m.filter = ""
		m.applyFilter()
	case tea.KeyEnter:
		m.searching = false
		if !m.running {
			cmd := m.start(false)
			return m, cmd
		}
	case tea.KeyUp:
		m.move(-1)
	case tea.KeyDown:
		m.move(1)
	case tea.KeyBackspace:
		if runes := []rune(m.filter); len(runes) > 0 {
			m.filter = string(runes[:len(runes)-1])
			m.applyFilter()
		} else {
			m.searching = false
		}
	case tea.KeySpace:
		m.filter += " "
		m.applyFilter()
	case tea.KeyRunes:
		m.filter += string(msg.Runes)
		m.applyFilter()
	}
	return m, nil
}

// applyFilter recomputes the visible plugins and keeps the cursor valid.
func (m *model) applyFilter() {
	needle := strings.ToLower(m.filter)
	shown := make([]plugin.Plugin, 0, len(m.plugins))
	for _, p := range m.plugins {
		haystack := strings.ToLower(p.Slug + " " + p.Name + " " + p.Category + " " + p.Description)
		if needle == "" || strings.Contains(haystack, needle) {
			shown = append(shown, p)
		}
	}
	m.shown = shown
	if m.cursor > len(shown)-1 {
		m.cursor = len(shown) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.offset = 0
	m.scroll()
}

// move shifts the cursor by delta entries and keeps it on screen.
func (m *model) move(delta int) {
	m.cursor += delta
	if m.cursor > len(m.shown)-1 {
		m.cursor = len(m.shown) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.scroll()
}

// scroll moves the window so the whole selected entry is visible.
func (m *model) scroll() {
	listW, _, height := m.sizes()
	rows := m.menuRows(listW - 2)
	start, end := block(rows, m.cursor)
	if start < 0 {
		m.offset = 0
		return
	}
	if start < m.offset {
		m.offset = start
	}
	if end >= m.offset+height {
		m.offset = end - height + 1
	}
	if max := len(rows) - height; m.offset > max {
		m.offset = max
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

// selected returns the plugin under the cursor.
func (m model) selected() (plugin.Plugin, bool) {
	if m.cursor < 0 || m.cursor >= len(m.shown) {
		return plugin.Plugin{}, false
	}
	return m.shown[m.cursor], true
}

// handleModalKey routes every key to the open one-line input.
func (m model) handleModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		value, arg := strings.TrimSpace(m.input.Value()), m.argMode
		m.input.Reset()
		m.modal, m.argMode = false, false
		if value == "" {
			m.profileAction = actionNone
			m.pending = nil
			m.note("nothing entered, nothing run", hintStyle)
			return m, nil
		}
		if arg {
			m.pendingArg = value
			return m, m.authorize()
		}
		return m, m.authenticate(value)
	case "esc":
		m.input.Reset()
		m.modal, m.argMode = false, false
		m.profileAction = actionNone
		m.pending = nil
		m.note("cancelled", hintStyle)
		return m, nil
	case "ctrl+c":
		return m.quit()
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// authenticate validates the password with sudo -v, which reads it from stdin
// and therefore never needs the terminal.
func (m *model) authenticate(secret string) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command(plugin.SudoPath, "-S", "-p", "", "-v")
		cmd.Stdin = strings.NewReader(secret + "\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		return sudoMsg{err: err, detail: strings.TrimSpace(stderr.String())}
	}
}

// banner is figlet's slant font, printed once into the idle output pane.
const banner = `          __      ____  _____
   ____  / /___  / __ \/ ___/
  / __ \/ /_  / / / / /\__ \
 / / / / / / /_/ /_/ /___/ /
/_/ /_/_/ /___/\____//____/`

// sudoCached reports whether sudo can run without a password right now.
func sudoCached() bool { return exec.Command(plugin.SudoPath, "-n", "true").Run() == nil }

// start runs the selected plugin, collecting the argument it declares and
// authenticating sudo first when it needs root or the caller forced root.
func (m *model) start(root bool) tea.Cmd {
	p, ok := m.selected()
	if !ok {
		return nil
	}
	if p.Builtin != "" {
		return nil
	}
	if !p.Executable {
		m.ran = true
		m.append(runner.Line{Text: fmt.Sprintf("%s is not executable: chmod +x %s", p.Slug, p.Path), IsErr: true})
		m.status, m.statusStyle = p.Slug+" is not executable", failStyle
		return nil
	}
	m.pending, m.pendingRoot, m.pendingArg = &p, root, ""
	if p.Prompt != "" {
		m.openModal(true, p.Prompt)
		return nil
	}
	return m.authorize()
}

// authorize runs the pending plugin, after asking for the sudo password when a
// cached timestamp cannot cover it.
func (m *model) authorize() tea.Cmd {
	p, root := *m.pending, m.pendingRoot
	if !(p.RequiresRoot || root) || os.Geteuid() == 0 || sudoCached() {
		m.pending = nil
		if p.Interactive {
			return m.onTerminal(p, root, m.pendingArg)
		}
		return m.exec(p, root, m.pendingArg)
	}
	m.openModal(false, "Password for "+user()+":")
	m.status, m.statusStyle = "sudo password needed", warnStyle
	return nil
}

// onTerminal suspends the TUI and gives the terminal to the plugin: that is the
// only way a prompt of its own (chezmoi apply --interactive, a git credential
// helper, an editor) can work.
func (m *model) onTerminal(p plugin.Plugin, root bool, arg string) tea.Cmd {
	name, args := p.Sudo(argv(arg), root)
	m.ran = true
	m.status, m.statusStyle = p.Slug+" is running on the terminal", warnStyle
	slug := p.Slug
	return tea.ExecProcess(exec.Command(name, args...), func(err error) tea.Msg {
		return terminalMsg{slug: slug, err: err}
	})
}

// argv turns the argument the modal collected into a command line.
func argv(arg string) []string {
	if arg == "" {
		return nil
	}
	return []string{arg}
}

// openModal opens the one-line input: as asks for a plugin argument, otherwise
// for the sudo password.
func (m *model) openModal(as bool, label string) {
	m.modal, m.argMode, m.modalLabel = true, as, label
	m.input.Reset()
	m.input.Placeholder = ""
	m.input.EchoMode = textinput.EchoNormal
	if !as {
		m.input.EchoMode = textinput.EchoPassword
	}
	m.input.Focus()
}

func (m *model) exec(p plugin.Plugin, root bool, arg string) tea.Cmd {
	m.running = true
	m.ran = true
	m.current = p.Slug
	m.out = nil
	m.follow = true
	m.started = time.Now()
	m.status, m.statusStyle = "running "+p.Slug+" · esc cancel", warnStyle

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.events = make(chan streamMsg, 256)
	m.done = make(chan struct{})
	ch, done := m.events, m.done
	name, args := p.Sudo(argv(arg), root)

	m.rebuild()
	go func() {
		err := runner.Run(ctx, name, args, func(l runner.Line) {
			select {
			case ch <- streamMsg{line: l}:
			case <-ctx.Done():
			}
		})
		select {
		case ch <- streamMsg{done: true, err: err}:
		case <-ctx.Done():
		}
		close(ch)
		close(done)
	}()
	return waitFor(ch)
}

// stop cancels the running plugin, if any.
func (m *model) stop() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
}

func (m *model) finish(err error) {
	m.running = false
	m.cancel = nil
	took := time.Since(m.started).Round(100 * time.Millisecond)

	switch {
	case err == nil:
		m.status = fmt.Sprintf("%s finished · exit 0 · %s", m.current, took)
		m.statusStyle = okStyle
	case errors.Is(err, context.Canceled):
		m.status, m.statusStyle = m.current+" cancelled", warnStyle
	default:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			m.status = fmt.Sprintf("%s failed · exit %d · %s", m.current, runner.ExitCode(exit), took)
		} else {
			m.status = fmt.Sprintf("%s failed · %v", m.current, err)
		}
		m.statusStyle = failStyle
	}
}

func (m *model) append(l runner.Line) {
	m.out = append(m.out, l)
	m.trim()
	m.rebuild()
}

// trim keeps the output ring at maxLines.
func (m *model) trim() {
	if len(m.out) > maxLines {
		m.out = m.out[len(m.out)-maxLines:]
	}
}

func waitFor(ch chan streamMsg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return streamMsg{done: true, err: context.Canceled}
		}
		return msg
	}
}

func (m *model) resize() {
	_, outW, innerH := m.sizes()
	m.vp.Width = outW - 2
	m.vp.Height = innerH
	m.rebuild()
	m.scroll()
}

// sizes returns the outer widths of both panes and their shared inner height.
func (m model) sizes() (listW, outW, innerH int) {
	w, h := m.w, m.h
	if w < 40 {
		w = 40
	}
	if h < 8 {
		h = 8
	}
	listW = w * 2 / 5
	if listW > 72 {
		listW = 72
	}
	if w-listW < 30 {
		listW = w - 30
	}
	innerH = h - 4 // header, status, and both pane borders
	if innerH < 3 {
		innerH = 3
	}
	return listW, w - listW, innerH
}

// rebuild renders the stored output into the viewport, wrapping to its width.
func (m *model) rebuild() {
	if len(m.out) == 0 {
		hint := "Select a plugin and press enter."
		if m.running {
			hint = "Waiting for output…"
		}
		m.vp.SetContent(hintStyle.Render(hint))
		return
	}
	width := m.vp.Width - 1
	var b strings.Builder
	for _, l := range m.out {
		for _, part := range wrap(l.Text, width) {
			if l.IsErr {
				part = errLineStyle.Render(part)
			}
			b.WriteString(part)
			b.WriteByte('\n')
		}
	}
	m.vp.SetContent(b.String())
	if m.follow {
		m.vp.GotoBottom()
	}
}

// wrap breaks a line at spaces, keeping its indentation, and hard-splits words
// that are wider than the pane.
func wrap(text string, width int) []string {
	if width < 2 {
		return []string{text}
	}
	indent := text[:len(text)-len(strings.TrimLeft(text, " \t"))]
	var out []string
	current := indent
	for _, word := range strings.Fields(text) {
		switch {
		case strings.TrimSpace(current) == "":
			current = indent + word
		case lipgloss.Width(current)+1+lipgloss.Width(word) <= width:
			current += " " + word
		default:
			out = append(out, current)
			current = indent + word
		}
	}
	return split(out, current, width)
}

// split appends remaining and cuts any line wider than width into chunks.
func split(lines []string, remaining string, width int) []string {
	out := make([]string, 0, len(lines)+1)
	for _, line := range append(lines, remaining) {
		for lipgloss.Width(line) > width {
			runes := []rune(line)
			n := min(width, len(runes))
			out = append(out, string(runes[:n]))
			line = string(runes[n:])
		}
		out = append(out, line)
	}
	return out
}

func (m model) View() string {
	listW, outW, innerH := m.sizes()
	title := titleStyle.Render("nlzOS ControlCenter")
	header := title + "  " + hintStyle.Render(truncate(m.dir, m.w-lipgloss.Width(title)-2))

	var body string
	if m.screen == screenProfiles {
		body = m.pane(m.profilesBody(m.w-2, innerH), 0, m.w, innerH)
	} else {
		left := m.pane(m.menu(listW-2, innerH), 0, listW, innerH)
		right := m.pane(m.output(outW, innerH), 1, outW, innerH)
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	}
	if m.modal {
		body = m.modalBox(lipgloss.Width(body), lipgloss.Height(body))
	}

	footer := m.footer()
	if m.screen == screenProfiles {
		footer = m.profilesFooter()
	}
	return lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
}

// output shows the streaming output, or the banner until the first plugin
// runs.
func (m model) output(width, height int) string {
	if !m.ran {
		return lipgloss.Place(width-2, height, lipgloss.Center, lipgloss.Center, bannerStyle.Render(banner))
	}
	return m.vp.View()
}

// modalBox centres the one-line input over the panes.
func (m model) modalBox(width, height int) string {
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("3")).
		Padding(0, 1)
	inner := width - 8
	if inner > 52 {
		inner = 52
	}
	if inner < 20 {
		inner = 20
	}
	m.input.Width = inner

	title := "sudo"
	if m.argMode && m.pending != nil {
		title = m.pending.Name
	}
	content := lipgloss.JoinVertical(lipgloss.Left,
		titleStyle.Render(title),
		m.modalLabel,
		m.input.View(),
		hintStyle.Render("enter confirm · esc cancel"),
	)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box.Render(content))
}

// user names the account sudo will ask about.
func user() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "root"
}

// firstLine returns the first line of detail, or err when detail is empty.
func firstLine(detail string, err error) string {
	if line, _, _ := strings.Cut(detail, "\n"); line != "" {
		return line
	}
	return err.Error()
}

// footer shows the status line and, when the terminal is wide enough, the keys.
func (m model) footer() string {
	// Order matters: the footer drops parts from the end, so the way out and
	// the way to run stay longest.
	hint := "enter run · q quit · ctrl+r root · / filter · tab output"
	switch {
	case m.modal:
		hint = "enter confirm · esc cancel"
	case m.searching:
		hint = "filter: " + m.filter + "▏ · enter run · ↑↓ pick · esc clear"
	case m.filter != "":
		hint = "filter: " + m.filter + " · esc clear"
	case m.focus == 1:
		hint = "tab back · pgup/pgdn scroll · q quit"
	}
	// Drop the least important hints first, so a narrow footer keeps the status
	// and at least the way out.
	return m.composeFooter(m.status, m.statusStyle, hint)
}

// composeFooter trims the hint parts until the status and the remaining hints
// fit the terminal width.
func (m model) composeFooter(status string, style lipgloss.Style, hint string) string {
	parts := strings.Split(hint, " · ")
	for len(parts) > 1 && lipgloss.Width(status)+2+lipgloss.Width(strings.Join(parts, " · ")) > m.w {
		parts = parts[:len(parts)-1]
	}
	if hint = strings.Join(parts, " · "); lipgloss.Width(status)+2+lipgloss.Width(hint) > m.w {
		return truncate(status, m.w)
	}
	return style.Render(status) + "  " + hintStyle.Render(hint)
}

func (m model) pane(content string, focus, width, height int) string {
	style := paneStyle
	if m.focus == focus {
		style = focusedStyle
	}
	return style.Width(width - 2).Height(height).Render(content)
}

// truncate shortens s to width columns, marking the cut with an ellipsis.
func truncate(s string, width int) string {
	if width < 2 || lipgloss.Width(s) <= width {
		return s
	}
	runes := []rune(s)
	for len(runes) > 0 && lipgloss.Width(string(runes)) > width-1 {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "\u2026"
}
