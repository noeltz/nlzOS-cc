package nlzos

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const stubMain = "#!/usr/bin/python3\n"

type entry struct {
	name string
	body string
	mode byte
}

func tarball(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(gzipWriter)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = tar.TypeReg
		}
		header := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: mode}
		if mode == tar.TypeDir {
			header.Size = 0
			header.Mode = 0o755
		}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if mode == tar.TypeReg {
			if _, err := archive.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func serve(t *testing.T, payload []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(payload)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestFetchExtractsInstaller(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/", mode: tar.TypeDir},
		{name: "nlzOS-main/install/main.py", body: stubMain},
		{name: "nlzOS-main/install/install.sh", body: "#!/bin/bash\n"},
		{name: "nlzOS-main/scripts/01_x.sh", body: "echo hi\n"},
	})
	server := serve(t, payload)

	snapshot, err := Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()

	main := installMain(snapshot.Dir)
	if _, err := os.Stat(main); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(snapshot.Script); err != nil {
		t.Error(err)
	}
	data, err := os.ReadFile(main)
	if err != nil || string(data) != stubMain {
		t.Errorf("install/main.py content = %q, %v", data, err)
	}
}

func TestFetchRefusesTraversal(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/install/main.py", body: stubMain},
		{name: "nlzOS-main/../../escape", body: "x"},
	})
	server := serve(t, payload)
	if _, err := Fetch(context.Background(), server.URL); err == nil {
		t.Fatal("traversal archive accepted")
	}
}

func TestFetchRefusesSymlink(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/install/main.py", body: stubMain},
		{name: "nlzOS-main/link", body: "/etc/passwd", mode: tar.TypeSymlink},
	})
	server := serve(t, payload)
	_, err := Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("symlink archive = %v", err)
	}
}

func TestFetchRefusesHardlink(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/install/main.py", body: stubMain},
		{name: "nlzOS-main/hard", body: "install/main.py", mode: tar.TypeLink},
	})
	server := serve(t, payload)
	_, err := Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("hardlink archive = %v", err)
	}
}

func TestFetchRefusesEmptyTopLevel(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "install/main.py", body: stubMain},
	})
	server := serve(t, payload)
	_, err := Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "missing install/main.py") {
		t.Fatalf("flat archive = %v", err)
	}
}

func TestFetchRejectsNon200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer server.Close()
	if _, err := Fetch(context.Background(), server.URL); err == nil {
		t.Fatal("403 accepted")
	}
}

func TestCleanupRemovesSnapshot(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/install/main.py", body: stubMain},
		{name: "nlzOS-main/install/install.sh", body: "#!/bin/bash\n"},
	})
	server := serve(t, payload)
	snapshot, err := Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	dir := snapshot.Dir
	snapshot.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("snapshot directory still exists: %v", err)
	}
	_ = filepath.Base(dir)
}

// requirePython skips the description tests on a host without the interpreter
// the installer itself requires.
func requirePython(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(pythonPath); err != nil {
		t.Skipf("%s is unavailable: %v", pythonPath, err)
	}
}

// writeMain places a fake installer entrypoint in dir.
func writeMain(t *testing.T, dir, program string) {
	t.Helper()
	path := installMain(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
}

// describeStub is a Python program that prints output on stdout.
func describeStub(output string) string {
	return "import sys\nsys.stdout.write(" + strconv.Quote(output) + ")\n"
}

func TestDescribeSnapshotDecodesStub(t *testing.T) {
	requirePython(t)
	snapshot := Snapshot{Dir: t.TempDir()}
	writeMain(t, snapshot.Dir, describeStub(sampleDescribe))

	cfg, err := snapshot.describe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.DefaultProfiles, ","); got != "base,desktop,cli" {
		t.Errorf("defaults = %v", got)
	}
	if got := strings.Join(cfg.Selectable(), ","); got != "base,cli,desktop,development" {
		t.Errorf("selectable = %v", got)
	}
	if got := strings.Join(cfg.Automatic(), ","); got != "kvm" {
		t.Errorf("automatic = %v", got)
	}
}

func TestDescribeRefusesUnsupportedInstaller(t *testing.T) {
	requirePython(t)
	snapshot := Snapshot{Dir: t.TempDir()}
	writeMain(t, snapshot.Dir, `import sys
sys.stderr.write("main.py: unsupported option --describe\n")
sys.exit(1)
`)

	_, err := snapshot.describe(context.Background())
	if err == nil {
		t.Fatal("installer without --describe accepted")
	}
	for _, want := range []string{"--describe", "exit status 1", "unsupported option --describe"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want %q", err, want)
		}
	}
}

func TestDescribeRefusesNonJSONOutput(t *testing.T) {
	requirePython(t)
	snapshot := Snapshot{Dir: t.TempDir()}
	writeMain(t, snapshot.Dir, describeStub("not json\n"))

	_, err := snapshot.describe(context.Background())
	if err == nil || !strings.Contains(err.Error(), "printed no JSON") {
		t.Fatalf("non-JSON output = %v", err)
	}
}
