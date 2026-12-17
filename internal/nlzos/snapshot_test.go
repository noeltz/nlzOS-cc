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
	"strings"
	"testing"
)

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
		{name: "nlzOS-main/config.toml", body: sampleConfig},
		{name: "nlzOS-main/install/install.sh", body: "#!/bin/bash\n"},
		{name: "nlzOS-main/scripts/01_x.sh", body: "echo hi\n"},
	})
	server := serve(t, payload)

	snapshot, err := Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()

	if _, err := os.Stat(snapshot.Config); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(snapshot.Script); err != nil {
		t.Error(err)
	}
	data, err := os.ReadFile(snapshot.Config)
	if err != nil || string(data) != sampleConfig {
		t.Errorf("config content = %q, %v", data, err)
	}
}

func TestFetchRefusesTraversal(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/config.toml", body: sampleConfig},
		{name: "nlzOS-main/../../escape", body: "x"},
	})
	server := serve(t, payload)
	if _, err := Fetch(context.Background(), server.URL); err == nil {
		t.Fatal("traversal archive accepted")
	}
}

func TestFetchRefusesSymlink(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "nlzOS-main/config.toml", body: sampleConfig},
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
		{name: "nlzOS-main/config.toml", body: sampleConfig},
		{name: "nlzOS-main/hard", body: "config.toml", mode: tar.TypeLink},
	})
	server := serve(t, payload)
	_, err := Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("hardlink archive = %v", err)
	}
}

func TestFetchRefusesEmptyTopLevel(t *testing.T) {
	payload := tarball(t, []entry{
		{name: "config.toml", body: sampleConfig},
	})
	server := serve(t, payload)
	_, err := Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "missing config.toml") {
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
		{name: "nlzOS-main/config.toml", body: sampleConfig},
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
