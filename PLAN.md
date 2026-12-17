# nlzOS-cc Development Plan

Binding execution plan for **nlzOS ControlCenter** — a small Go binary named **`nlz`** that
runs shell scripts (plugins) from one directory, either as a split-pane TUI or as a plain
command. Every user-facing string is English.

## 1. Goal

A fresh openSUSE Tumbleweed or Slowroll host gets one static binary that lists,
runs, and streams a user's admin shell scripts, plus one built-in screen that
manages the nlzOS installer profile selection. Nothing else: no config format
of its own beyond script headers, no daemon, no state, no PTY emulation. The
only file it writes is nlzOS's profile override.

Scope is Tumbleweed and Slowroll only. Other distributions are not detected,
not supported, and not worked around.

## 2. Modes

1. **TUI** (`nlz`, no subcommand) — list of discovered plugins on the left,
   streamed output of the selected plugin on the right, status line at the bottom.
   A built-in `nlzOS Profiles` entry in category `System` opens the profile screen
   instead of a shell plugin.
2. **CLI** — `nlz list`, `nlz run <plugin> [args...]`, `nlz help`.
   Output goes straight to the terminal, the plugin's exit code is the exit code.

`--plugin-dir DIR` (or `--plugin-dir=DIR`) is a leading option and must come
before the subcommand; everything after the subcommand is passed to the plugin.

## 3. Plugins

A plugin is an executable `*.sh` file. It is described by comment headers:

```sh
#!/bin/bash
# nlz: name=Snapper List
# nlz: description=List existing Snapper snapshots
# nlz: category=Snapshots
# nlz: requires-root=true
```

Keys are `name`, `description`, `category`, `requires-root`; unknown keys are
ignored. Defaults: name from the file name, category `General`, no root.

* Slug = file name without `.sh`, numeric prefix removed (`10-health-check.sh` →
  `health-check`). `nlz run` accepts slug, file name, or display name.
* Non-executable `.sh` files are listed but marked `noexec`; running them is
  refused with a hint to `chmod +x`.
* Discovery is `~/.config/nlz/plugins` (or `$XDG_CONFIG_HOME/nlz/plugins`), or
  `--plugin-dir`. No `/etc` directory.
* Plugins are non-interactive by contract: stdin is `/dev/null`, there is no PTY.
  Scripts must not prompt. A plugin that declares `interactive=true` is the
  exception: the TUI suspends itself (`tea.ExecProcess`), the script runs on the
  real terminal with its own prompts, and the TUI returns with its exit status
  (`chezmoi apply --interactive` is the case that needs it).

## 4. Privileges

`requires-root=true` plugins are run through `sudo`:

* CLI: the password is read with `term.ReadPassword` (echo off), validated with
  `sudo -S -v`, then the plugin runs as `sudo -n -- <plugin>`. sudo itself never
  gets the terminal: the runner gives every child `/dev/null` and its own process
  group, where sudo could neither disable echo nor read a password.
* TUI: the same two steps from an overlay in the pane, then the plugin streams as
  `sudo -n -- <plugin>`.

Without `requires-root`, or when already root, no sudo is involved.

## 5. Runtime behaviour

* Child processes get their own process group. `Ctrl+C`/`Esc` (or SIGINT to
  `nlz`) sends SIGTERM to the group, SIGKILL after 2s.
* `Run` creates its own stdout/stderr pipes and stops reading once the plugin
  itself exits: a plugin that leaves a background child holding the pipe returns
  when the plugin ends, not when that child does (buffered output is still
  drained, with a 200 ms grace).
* No timeout: `zypper dup` may legitimately run for an hour. Cancellation is
  explicit.
* Broken pipe/exit code handling: the plugin's exit code is propagated verbatim;
  `nlz`'s own errors (unknown plugin, ambiguous name, not executable) exit 1,
  usage errors exit 2, cancellation exits 130.

## 6. Layout

```text
main.go                      # os.Exit(cli.Main(os.Args[1:]))
internal/plugin/plugin.go    # discovery, header parsing, slug, resolve
internal/runner/runner.go    # process group, line streaming, cancellation
internal/cli/cli.go          # routing, list, run, help, elevation
internal/ui/ui.go            # bubbletea model, panes, keybindings
plugins/                     # starter plugins
scripts/install-dev.sh       # build, install, update
README.md
```

Dependencies: `bubbletea`, `bubbles` (viewport only; the list is rendered by
hand), `lipgloss`. Default Lipgloss styling, no branding theme.

`scripts/install-dev.sh` is both the installer and the updater. A rebuild
replaces the binary under a new inode, so a running `nlz` is unaffected, and the
bundled plugins are refreshed. It records the shipped set (name and SHA-256) in
`~/.config/nlz/plugins/.installed`: a deployed file that still matches the
record is replaced, one that does not is a local edit and is kept with
`kept your version`. Without a record (an install from before the manifest) the
bundled names are refreshed once. Plugin files the installer never shipped are
never touched.

## 7. Starter plugins

| File | Purpose |
| --- | --- |
| `10-health-check.sh` | failed units, disk usage, Btrfs state, recent journal errors |
| `20-snapper-list.sh` | list snapshots (root) |
| `30-snapper-create.sh` | create a snapshot, description from `$1` (root) |
| `40-zypper-update.sh` | `zypper refresh` + `zypper dup --non-interactive` (root) |
| `50-chezmoi-connect.sh` | `chezmoi init` + validation + `chezmoi apply --interactive`, repo passed as `$1` (interactive) |
| `51-chezmoi-disconnect.sh` | `chezmoi purge --force`, target state untouched |
| `52-chezmoi-status.sh` | source path and origin URL of the connected repo |

Each checks for its binaries first and fails with a clear English message.

The Dotfiles plugins drive chezmoi through its own commands only (`init`,
`apply`, `purge`, `managed`, `source-path`, `git -- remote get-url origin`) with
`--no-tty`, because the TUI gives the script no terminal. A repository counts as
chezmoi-managed when its source state carries chezmoi markers (`dot_*`,
`*.tmpl`, `.chezmoi*`, attribute prefixes); chezmoi turns every file into a
target, so "managed" alone proves nothing. Connect validates before it applies
and rolls back with `chezmoi purge --force` when the check fails.

## 8. TUI keys

`↑/↓/j/k` move, `pgup/pgdn/home/end` jump in the list or scroll the output
pane, `/` filter (substring over slug, name, category and description; `↑/↓`
pick, `enter` runs the selection and keeps the filter, `esc` clears it), `tab`
switch pane, `enter` run (asking first for the argument a `prompt=` header
declares), `ctrl+r` run as root,
`esc` cancel a running plugin, `q`/`ctrl+c` quit. Output follows the tail until
the user scrolls up.

## 9. Tests

Only what carries logic: header parsing, slug/resolve, runner (output, exit code,
cancellation), nlzOS config parsing, override validation and round-trip, removal
planning, and archive extraction (including traversal and symlink refusal). No
TUI tests, no golden files, no fixtures beyond temp files and a local
`httptest` server.

## 10. Out of scope

Mouse support, log export, themes, plugin arguments in the TUI, plugin
dependencies/ordering metadata, a config file of its own, `/etc` discovery,
editing package lists or creating profiles, pinned installer versions, executing
host-changing steps without showing the terminal, non-openSUSE distributions,
packaging (an install script is enough).

## 11. Verification

No automated TUI tests. Checks for every change:

```bash
gofmt -l . && go vet ./... && go test ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o nlz .
```

Manual, on the author's host:

* `nlz list`, `nlz run <plugin>`, `nlz help`, unknown plugin and unknown
  command exit codes (1 and 2), plugin exit code propagation, SIGINT during a
  run exits 130 and leaves no child process.
* TUI: split panes render, `enter` streams output, `esc` cancels and stops the
  output, `q` while running leaves no orphaned process, filter narrows the list,
  `tab` scrolls a long output and stops following the tail.
* `interactive=true` plugin: the pane is replaced by the terminal until the
  script exits — `chezmoi apply --interactive` answers its own questions, and the
  TUI returns with `exit N` in the footer and one line in the pane.
* `requires-root` plugin: both the CLI and the TUI prompt themselves and validate
  with `sudo -S -v` (password over a pipe, no terminal handoff, no alt-screen
  teardown), then stream `sudo -n <plugin>`.
* Profiles: the entry appears under `System`, `enter` downloads the archive and
  lists only profiles without `detection`, `base` cannot be deselected, `a`
  writes `~/.config/nlzOS/config.toml` and suspends the TUI for the installer.
  The installer merges the override over whichever configuration it loads,
  default or `--config`. Removing
  packages is offered only after a successful install and never runs
  unattended.
  A cached sudo timestamp skips the overlay; a wrong password reopens it with
  sudo's first error line. The overlay collects an argument too: a `prompt=`
  plugin asks for its argument before sudo, so the same one-line input serves
  both, and `nlz run <plugin> <value>` takes the argument from the shell. `ctrl+r` forces the same path for a plugin that does
  not declare root.
* The menu is grouped: plugins sort by `category` then file name; a heading row
  with the category's count opens a category, its entries follow each other
  without a gap, and one blank row separates two categories. The rows are built
  in `internal/ui` instead of a `bubbles/list` delegate, so entries can differ in
  height and the visible window follows the cursor.
* The idle output pane centres a static `nlzOS` banner in figlet's slant font
  (`banner` in `internal/ui`, magenta) with `lipgloss.Place`; it disappears as
  soon as a plugin runs. No external command is involved.
* The layout follows the terminal: panes take 40%/60% of the width (list capped at
  72), the menu wraps its description over two rows, and the key hints drop out
  when the footer cannot fit them.
* `scripts/install-dev.sh` handles one `sudo` caller per machine: it seeds the
  caller's `~/.config/nlz/plugins` without overwriting local edits and refuses to
  run as root, where `$HOME` would point at root's own directory. A missing
  plugin directory fails in `plugin.Load` with an actionable hint.

