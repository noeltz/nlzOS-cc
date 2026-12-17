// Package cli routes command line invocations to the CLI commands or the TUI.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/noeltz/nlzOS-cc/internal/plugin"
	"github.com/noeltz/nlzOS-cc/internal/runner"
	"github.com/noeltz/nlzOS-cc/internal/ui"
)

const usage = `nlzOS ControlCenter - run openSUSE admin shell plugins.

Usage:
  nlz                      open the terminal UI
  nlz list                 list discovered plugins
  nlz run <plugin> [args]  run one plugin, streaming its output
  nlz help                 show this help

Options:
  --plugin-dir DIR         plugin directory (default: ~/.config/nlz/plugins)

Plugins are executable *.sh files. Arguments after the plugin name are passed
to the script unchanged. The plugin's exit code becomes nlz's exit code.
`

// Main runs nlz and returns its exit code.
func Main(argv []string) int {
	dir, args, err := splitPluginDir(argv)
	if err != nil {
		return fail(2, err)
	}
	if len(args) == 0 {
		return tui(dir)
	}
	switch args[0] {
	case "list":
		if len(args) > 1 {
			fmt.Fprintf(os.Stderr, "nlz: list takes no arguments (--plugin-dir goes before the command)\n")
			return 2
		}
		return list(dir)
	case "run":
		return run(dir, args[1:])
	case "help", "-h", "--help":
		fmt.Print(usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "nlz: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

// splitPluginDir extracts the leading --plugin-dir option. Everything from the
// first other argument on is handed to the command untouched, so a plugin can
// receive its own flags.
func splitPluginDir(argv []string) (string, []string, error) {
	var dir string
	set := false
	for i := 0; i < len(argv); i++ {
		switch arg := argv[i]; {
		case arg == "--plugin-dir":
			if i+1 >= len(argv) {
				return "", nil, errors.New("--plugin-dir needs a directory")
			}
			i++
			dir, set = argv[i], true
		case strings.HasPrefix(arg, "--plugin-dir="):
			dir, set = strings.TrimPrefix(arg, "--plugin-dir="), true
		default:
			return dir, argv[i:], checkDir(dir, set)
		}
	}
	return dir, nil, checkDir(dir, set)
}

func checkDir(dir string, set bool) error {
	if set && dir == "" {
		return errors.New("--plugin-dir needs a directory")
	}
	return nil
}

func list(dir string) int {
	dir = plugin.Dir(dir)
	plugins, err := plugin.Load(dir)
	if err != nil {
		return fail(1, err)
	}
	if len(plugins) == 0 {
		fmt.Printf("No plugins found in %s\n", dir)
		return 0
	}
	out := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(out, "PLUGIN\tCATEGORY\tROOT\tNAME")
	for _, p := range plugins {
		root, name := "no", p.Name
		if p.RequiresRoot {
			root = "yes"
		}
		if !p.Executable {
			name += " (not executable)"
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", p.Slug, p.Category, root, name)
	}
	return flush(out)
}

func run(dir string, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, "nlz: run needs a plugin name\n\n"+usage)
		return 2
	}
	plugins, err := plugin.Load(plugin.Dir(dir))
	if err != nil {
		return fail(1, err)
	}
	p, err := plugin.Resolve(plugins, args[0])
	if err != nil {
		return fail(1, err)
	}
	if !p.Executable {
		return fail(1, fmt.Errorf("%s is not executable: chmod +x %s", p.Slug, p.Path))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Authenticate before the run: the runner gives its child no terminal, so
	// sudo there can neither turn echo off nor read a password.
	if p.RequiresRoot && os.Geteuid() != 0 {
		if err := authorize(); err != nil {
			return fail(1, err)
		}
	}

	name, argv := p.Sudo(args[1:], false)
	err = runner.Run(ctx, name, argv, func(line runner.Line) {
		out := os.Stdout
		if line.IsErr {
			out = os.Stderr
		}
		fmt.Fprintln(out, line.Text)
	})
	if ctx.Err() != nil {
		return 130
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return runner.ExitCode(exit)
	}
	if err != nil {
		return fail(1, err)
	}
	return 0
}

// authorize asks sudo for a timestamp on the terminal, with echo off, so the
// plugin itself can run as `sudo -n`.
func authorize() error {
	if exec.Command(plugin.SudoPath, "-n", "true").Run() == nil {
		return nil // a cached timestamp needs no password
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("sudo needs a password and stdin is not a terminal")
	}
	fmt.Fprint(os.Stderr, "sudo password: ")
	secret, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	if len(secret) == 0 {
		return errors.New("no password entered")
	}
	cmd := exec.Command(plugin.SudoPath, "-S", "-p", "", "-v")
	cmd.Stdin = strings.NewReader(string(secret) + "\n")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sudo authentication failed: %w", err)
	}
	return nil
}

func tui(dir string) int {
	dir = plugin.Dir(dir)
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		fmt.Fprint(os.Stderr, "nlz: the TUI needs a terminal on stdin and stdout; use `nlz list` or `nlz run <plugin>`\n")
		return 2
	}
	plugins, err := plugin.Load(dir)
	if err != nil {
		return fail(1, err)
	}
	if err := ui.Run(plugins, dir); err != nil {
		return fail(1, err)
	}
	return 0
}

func fail(code int, err error) int {
	fmt.Fprintln(os.Stderr, "nlz:", err)
	return code
}

func flush(w *tabwriter.Writer) int {
	if err := w.Flush(); err != nil {
		return fail(1, err)
	}
	return 0
}
