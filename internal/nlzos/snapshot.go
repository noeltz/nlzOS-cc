package nlzos

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// SnapshotURL is the installer archive nlzOS-cc downloads before opening the
// profile screen. nlzOS has no versions, so the current main branch is the
// only meaningful source.
const SnapshotURL = "https://codeload.github.com/noeltz/nlzOS/tar.gz/refs/heads/main"

const (
	maxArchive = 64 << 20 // compressed and uncompressed payload
	maxFiles   = 5000
)

// pythonPath is the interpreter the installer's entrypoint runs under.
const pythonPath = "/usr/bin/python3"

// describeTimeout bounds the description command, which only reads and prints.
const describeTimeout = 30 * time.Second

// Snapshot is an extracted installer tree in a temporary directory.
type Snapshot struct {
	Dir    string
	Script string // <Dir>/install/install.sh
}

// installMain is the installer entrypoint that describes its profiles.
func installMain(dir string) string {
	return filepath.Join(dir, "install", "main.py")
}

// Close removes the extracted tree.
func (s *Snapshot) Close() {
	if s != nil && s.Dir != "" {
		_ = os.RemoveAll(s.Dir)
	}
}

// Fetch downloads and extracts the installer archive.
func Fetch(ctx context.Context, url string) (*Snapshot, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "nlzOS-cc")
	client := &http.Client{Timeout: 2 * time.Minute}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("cannot download the nlzOS installer: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cannot download the nlzOS installer: %s", response.Status)
	}

	dir, err := os.MkdirTemp("", "nlzOS-installer-*")
	if err != nil {
		return nil, err
	}
	if err := extract(io.LimitReader(response.Body, maxArchive), dir); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}

	snap := &Snapshot{
		Dir:    dir,
		Script: filepath.Join(dir, "install", "install.sh"),
	}
	for _, path := range []string{installMain(dir), snap.Script} {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			os.RemoveAll(dir)
			return nil, fmt.Errorf("the nlzOS archive is missing install/%s", filepath.Base(path))
		}
	}
	return snap, nil
}

// describe asks the installer which profiles it offers. The command is
// unprivileged and reads no configuration file, so the answer is exactly the
// set the installer itself would activate.
func (s *Snapshot) describe(ctx context.Context) (Config, error) {
	ctx, cancel := context.WithTimeout(ctx, describeTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, pythonPath, "-B", installMain(s.Dir), "--describe")
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return Config{}, fmt.Errorf("cannot run %s install/main.py --describe: %v%s", pythonPath, err, stderrNote(stderr.String()))
	}
	if !json.Valid(stdout.Bytes()) {
		return Config{}, fmt.Errorf("install/main.py --describe printed no JSON%s", stderrNote(stderr.String()))
	}
	return parseDescribeOutput(stdout.Bytes())
}

// stderrNote appends the first stderr line of a failed description command.
func stderrNote(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return ": " + line
		}
	}
	return ""
}

// extract writes the regular files of a GitHub tarball under dir, dropping the
// archive's top-level directory. Links, devices, and paths that escape dir are
// refused, and the entry count and payload budget are capped.
func extract(reader io.Reader, dir string) error {
	gzipReader, err := gzip.NewReader(reader)
	if err != nil {
		return fmt.Errorf("the nlzOS archive is not gzip: %w", err)
	}
	defer gzipReader.Close()

	archive := tar.NewReader(gzipReader)
	var total int64
	files := 0
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("cannot read the nlzOS archive: %w", err)
		}
		files++
		if files > maxFiles {
			return errors.New("the nlzOS archive has too many entries")
		}

		name := strings.TrimPrefix(header.Name, "./")
		parts := strings.SplitN(name, "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			continue // the top-level directory itself
		}
		relative := filepath.FromSlash(parts[1])
		if !filepath.IsLocal(relative) {
			return fmt.Errorf("the nlzOS archive contains an unsafe path %q", header.Name)
		}
		target := filepath.Join(dir, relative)

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if header.Size < 0 || header.Size > maxArchive {
				return fmt.Errorf("the nlzOS archive entry %q is too large", header.Name)
			}
			total += header.Size
			if total > maxArchive {
				return errors.New("the nlzOS archive is too large")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(file, archive, header.Size)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("the nlzOS archive contains unsupported entry %q", header.Name)
		}
	}
	return nil
}

// Load fetches the installer, asks it to describe its profiles, and reads the
// local profile override. A missing or unusable override selects the installer's
// defaults and returns a warning, so a stale file cannot lock the screen.
func Load(ctx context.Context) (*Snapshot, Config, []string, string, error) {
	snapshot, err := Fetch(ctx, SnapshotURL)
	if err != nil {
		return nil, Config{}, nil, "", err
	}
	config, err := snapshot.describe(ctx)
	if err != nil {
		snapshot.Close()
		return nil, Config{}, nil, "", err
	}

	path, err := OverlayPath()
	if err != nil {
		snapshot.Close()
		return nil, Config{}, nil, "", err
	}
	snapshotSelection, err := ReadOverlay(path)
	selection := config.DefaultProfiles
	warning := ""
	switch {
	case err != nil:
		warning = "ignoring " + path + ": " + err.Error()
	case snapshotSelection != nil:
		if err := config.ValidateSelection(snapshotSelection); err != nil {
			warning = "ignoring " + path + ": " + err.Error()
		} else {
			selection = snapshotSelection
		}
	}
	return snapshot, config, selection, warning, nil
}
