# nlzOS-cc

nlzOS ControlCenter: one static Go binary (`nlz`) that runs your openSUSE admin
shell scripts, in a split-pane terminal UI or straight from the command line, and
manages the nlzOS installer's profile selection.

Built for openSUSE Tumbleweed and Slowroll, as the administrative companion to
[nlzOS](https://github.com/noeltz/nlzOS). No daemon and no state of its own: the
only file it writes is nlzOS's profile override.

## Install

The nlzOS installer builds and installs the current `main` for you through
`08_nlzos_cc.sh`; nothing else is needed on a freshly installed host. To install
or update it by hand:

```bash
./scripts/install-dev.sh            # builds nlz, installs ~/.local/bin/nlz, and
                                    # syncs ~/.config/nlz/plugins with the
                                    # bundled plugins
./scripts/install-dev.sh /usr/local/bin
```

Running it again is an update: the binary is rebuilt and replaced under a new
inode (a running `nlz` keeps working), and the bundled plugins are refreshed.
The installer records what it shipped in `~/.config/nlz/plugins/.installed`, so
a plugin you edited is left alone and reported as `kept your version` instead of
being overwritten. Put local plugins in files of your own instead of editing a
bundled one, and they are never touched.

## Usage

```bash
nlz                          # terminal UI
nlz list                     # tabular plugin list
nlz run health-check         # run one plugin, output goes to your terminal
nlz run snapper-create "before the update"
nlz help
```

`--plugin-dir DIR` overrides the plugin directory and must come before the
subcommand; everything after the subcommand belongs to the plugin:

```bash
nlz --plugin-dir ./plugins list
```

Exit codes: the plugin's own exit code is passed through; `nlz` errors exit 1,
usage errors 2, cancelled runs 130.

## nlzOS profiles

A built-in row at the bottom of the TUI list, `nlzOS Profiles` (category
`System`), chooses which nlzOS installer profiles this machine keeps. `enter`
opens it. It is not a shell plugin: it cannot be deleted and does not appear in
`nlz list`.

Opening the screen downloads the current nlzOS `main` archive, so the profile
list and the installer that runs come from the same revision. The list is the
installer's own: `nlz` runs `/usr/bin/python3 -B install/main.py --describe`
and decodes the JSON it prints (schema 1), so the ControlCenter no longer parses
`config.toml` and refuses a description it does not understand instead of
guessing. That makes `/usr/bin/python3` 3.11 or newer, the same interpreter the
installer requires, a requirement of the screen. Profiles with hardware
detection are listed as automatic and cannot be selected by hand; `base` is
always selected. `space` toggles a profile, `a` applies the selection, `esc`
returns to the plugin list, and `r` retries after a download error.

Applying saves the selection to `~/.config/nlzOS/config.toml` in the sudo
caller's home:

```toml
default_profiles = ["base", "desktop", "cli"]
```

That is the only key the file may contain. The installer merges it over
whichever configuration it loads, default or `--config`, because the profile
selection is a user choice and not part of the configuration file. The
installer refuses a symlink, a file owned by someone else or writable by the
group or world, unknown profiles, or a selection that drops `base` or names a detected profile.

After saving, the TUI is suspended and `sudo bash <archive>/install/install.sh`
runs on the real terminal, so Zypper's proposal and prompts are yours to review.
Deselecting a profile never removes packages during the install. After a
successful run the screen lists the installed packages that only the deselected
profiles requested and runs an interactive `zypper remove` only if you confirm
it. Removal reads `rpm`; without it the proposal is skipped with a warning.

The screen needs a network connection to nlzOS `main`; without one it reports
the error and writes nothing. The archive lives in a temporary directory and is
deleted when the screen closes or `nlz` exits.

## Plugins

A plugin is an executable `*.sh` file in `~/.config/nlz/plugins`
(`$XDG_CONFIG_HOME/nlz/plugins`). Metadata lives in comment headers:

```sh
#!/bin/bash
# nlz: name=Snapper List
# nlz: description=List existing Snapper snapshots
# nlz: category=Snapshots
# nlz: requires-root=true
set -euo pipefail
snapper list
```

`prompt=` makes the TUI ask for one line before running and passes it as the
first argument; the same script run as `nlz run <plugin> <value>` takes it from
the command line. A `requires-root` plugin with a prompt asks both, argument
first.

`interactive=true` means the plugin needs the terminal, not just an output
stream: the TUI suspends itself, the script gets the real terminal and may
prompt (as `chezmoi apply --interactive` does for every file that differs),
and when it exits the TUI comes back with its exit status. Everything else runs
with stdin on `/dev/null` and no PTY, so a plugin that prompts anyway fails
instead of hanging.

The `Dotfiles` category drives chezmoi with its own commands: `Chezmoi Connect`
clones and applies a repository (it refuses anything whose source state has no
`dot_*`, `*.tmpl` or `.chezmoi*` entries, and rolls back with `chezmoi purge`),
`Chezmoi Disconnect` forgets the repository while leaving the deployed files in
place, and `Chezmoi Status` prints the source directory and the origin URL.

* Metadata must sit in the leading comment block: parsing stops at the first
  line that is neither blank nor a comment.
* `name` defaults to the file name, humanized (`20-health-check.sh` → "Health
  Check"), `category` to `General`. An empty `requires-root` or any value other
  than `true`/`TRUE` means "not root".
* The slug is the file name without `.sh` and without a leading `NN-` ordering
  prefix: `20-snapper-list.sh` → `snapper-list`. `nlz run` accepts the slug, the
  file name, or the display name.
* The menu groups plugins by `category`: the category becomes a section heading
  (with its plugin count) and the plugins follow under it, sorted by file name.
  Entries of one category follow each other without a gap; a blank line and the
  heading separate two categories.
* `/` filters on slug, name, category and description (case-insensitive
  substring), keeping the headings of whatever still matches. `↑`/`↓` pick while
  filtering, `enter` runs the selection and leaves the filter in place, `esc`
  clears it.
* Non-executable scripts are listed with `(not executable)` and refused when run.
* Plugins inherit `nlz`'s environment. `btrfs`, `snapper`, and other `/usr/sbin`
  tools are missing from an unprivileged `PATH` on openSUSE unless the plugin
  extends it or runs as root.
* Root plugins ask for the sudo password in an overlay inside the TUI: the
  password goes to `sudo -S -v` over a pipe and never touches the terminal, so
  the TUI is not replaced by a password prompt.
* No PTY: stdin is `/dev/null`, so plugins must never prompt. Use
  `--non-interactive` flags (`zypper --non-interactive`, `snapper`, ...).
* `requires-root=true` plugins run through `sudo`. Neither `nlz run` nor the TUI
  lets sudo own the terminal: `nlz run` reads the password with echo off
  (`term.ReadPassword`), validates it with `sudo -S -v`, and then runs
  `sudo -n -- <plugin>`; the TUI does the same from its overlay. A cached
  timestamp skips the prompt.
* Plugin output is streamed line by line, ending a line at `\n` or `\r` (so
  progress output such as zypper's rewrites the pane instead of arriving at the
  end). A line longer than 64 KiB is cut and marked with ` …`. Only the TUI
  colours stderr; `nlz run` keeps stdout and stderr apart.

## TUI keys

| Key | Action |
| --- | --- |
| `↑`/`↓`, `j`/`k` | move in the plugin list |
| `pgup`/`pgdn`, `home`/`end` | jump in the plugin list, scroll in the output pane |
| `/` | filter plugins (`↑`/`↓` pick, `enter` runs, `esc` clears) |
| `enter` | run the selected plugin, or open the selected built-in |
| `ctrl+r` | run the selected plugin as root |
| `tab` | focus the output pane / back to the list |
| `esc` | cancel the running plugin, or clear the filter |
| `q`, `ctrl+c` | quit (cancels a running plugin) |

Output follows the tail while a plugin runs and stops following as soon as you
scroll up.

Until the first plugin runs, the output pane shows `nlzOS` in figlet's slant
font, centred and in magenta; the banner gives way to the output as soon as a
plugin runs.

## Layout

```text
main.go                      entry point
internal/plugin/plugin.go    discovery, header metadata, slug, resolve
internal/runner/runner.go    process group, line streaming, cancellation
internal/nlzos/config.go     profile description, profile override, removal plan
internal/nlzos/snapshot.go   installer archive download, extraction, and description
internal/nlzos/rpm.go        installed-package lookup for removals
internal/cli/cli.go          routing, list, run, help, sudo wrapping
internal/ui/ui.go            bubbletea model, panes, keybindings
internal/ui/builtin.go       built-in menu entries
internal/ui/profiles.go      nlzOS Profiles screen
plugins/                     starter plugins (health check, snapper, zypper)
scripts/install-dev.sh       build + install
```

## Development

```bash
gofmt -l .
go vet ./...
go test ./...
go build ./...
```

Tests cover metadata parsing, plugin resolution, the runner (output, exit
codes, cancellation), and the nlzOS layer (config parsing, override validation,
removal planning, archive extraction). Start the TUI with
`go run . --plugin-dir ./plugins`.
