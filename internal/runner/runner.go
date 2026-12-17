// Package runner executes a plugin in its own process group and streams its
// output line by line.
package runner

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ExitCode maps a plugin's exit status, including death by signal, to a
// shell-style exit code.
func ExitCode(err *exec.ExitError) int {
	if code := err.ExitCode(); code >= 0 {
		return code
	}
	if status, ok := err.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return 1
}

// maxLine bounds a single output line so pathological output cannot exhaust
// memory; longer lines are cut and marked with an ellipsis.
const maxLine = 64 * 1024

// Line is one line of plugin output.
type Line struct {
	Text  string
	IsErr bool // written to stderr
}

// Run executes name with args, writes nothing to the plugin's stdin, and calls
// emit for every output line from two goroutines, one per stream, so emit must
// be safe for concurrent use. Cancelling ctx terminates the whole process group.
// The returned error is the plugin's own error (an *exec.ExitError on non-zero
// exit) or ctx.Err() when the run was cancelled.
func Run(ctx context.Context, name string, args []string, emit func(Line)) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A nil Stdin means the child reads /dev/null: plugins must not prompt.

	// The pipes are created here rather than with cmd.StdoutPipe so Run decides
	// when reading ends: a plugin may leave a background child holding the write
	// end, and that child must not keep nlz waiting for it.
	outR, outW, err := os.Pipe()
	if err != nil {
		return err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{outR, outW, errR, errW} {
			f.Close()
		}
		return err
	}
	outW.Close()
	errW.Close()

	var wg sync.WaitGroup
	for _, pipe := range []struct {
		r     *os.File
		isErr bool
	}{{outR, false}, {errR, true}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scan(pipe.r, pipe.isErr, emit)
		}()
	}

	exited := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			terminate(cmd.Process.Pid, exited)
		case <-exited:
		}
	}()

	err = cmd.Wait()
	close(exited)

	// Collect what is still buffered, then stop reading: the plugin itself has
	// exited, so anything left writing to the pipe is a child of its own.
	drained := make(chan struct{})
	go func() {
		wg.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(200 * time.Millisecond):
		outR.Close()
		errR.Close()
	}
	<-drained

	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func scan(r io.Reader, isErr bool, emit func(Line)) {
	reader := bufio.NewReaderSize(r, 32*1024)
	var line []byte
	cut, skipLF := false, false
	flush := func() {
		text := strings.TrimRight(string(line), "\r\n")
		if cut {
			text += " …"
		}
		emit(Line{Text: text, IsErr: isErr})
		line, cut = line[:0], false
	}
	for {
		b, err := reader.ReadByte()
		if err != nil {
			if len(line) > 0 || cut {
				flush()
			}
			return
		}
		switch {
		case b == '\r':
			// A carriage return ends a line too: zypper and curl rewrite one
			// progress line instead of printing many.
			flush()
			skipLF = true
		case b == '\n':
			if skipLF {
				skipLF = false
				continue
			}
			flush()
		default:
			skipLF = false
			if len(line) < maxLine {
				line = append(line, b)
			} else {
				cut = true
			}
		}
	}
}

// terminate asks the process group to stop and kills it if it lingers.
func terminate(pid int, exited <-chan struct{}) {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
