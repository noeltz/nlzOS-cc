package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin.sh")
	if err := os.WriteFile(path, []byte("#!/bin/bash\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunStreamsOutput(t *testing.T) {
	path := script(t, "echo out\necho err >&2\n")

	var mu sync.Mutex
	var got []Line
	collect := func(l Line) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, l)
	}
	if err := Run(context.Background(), path, nil, collect); err != nil {
		t.Fatal(err)
	}
	var out, errOut []string
	for _, l := range got {
		if l.IsErr {
			errOut = append(errOut, l.Text)
		} else {
			out = append(out, l.Text)
		}
	}
	// stdout and stderr are separate pipes, so only their contents are ordered.
	if len(out) != 1 || out[0] != "out" {
		t.Errorf("stdout = %v", out)
	}
	if len(errOut) != 1 || errOut[0] != "err" {
		t.Errorf("stderr = %v", errOut)
	}
}

func TestRunReturnsExitCode(t *testing.T) {
	err := Run(context.Background(), script(t, "exit 3\n"), nil, func(Line) {})
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("err = %v, want exit code 3", err)
	}
}

// Progress output rewrites one line with a carriage return.
func TestRunSplitsOnCarriageReturn(t *testing.T) {
	var mu sync.Mutex
	var got []string
	err := Run(context.Background(), script(t, "printf 'down 10%%\\rdown 20%%\\rdone\\n'\n"), nil, func(l Line) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, l.Text)
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"down 10%", "down 20%", "done"}
	if len(got) != len(want) {
		t.Fatalf("lines = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("lines = %q, want %q", got, want)
		}
	}
}

// A plugin may start a daemon that inherits the pipes; Run must return when the
// plugin itself exits instead of waiting for that child.
func TestRunIgnoresBackgroundChild(t *testing.T) {
	start := time.Now()
	if err := Run(context.Background(), script(t, "sleep 5 &\necho started\n"), nil, func(Line) {}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("Run waited %s for a background child", took)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	start := time.Now()
	err := Run(ctx, script(t, "sleep 30\n"), nil, func(Line) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("cancellation took %s", took)
	}
}
