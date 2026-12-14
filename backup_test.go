package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRejectsDestinationInsideSourceByIdentity(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "LocalGitSource")
	if err := os.MkdirAll(filepath.Join(source, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(source, alias); err != nil {
		t.Fatal(err)
	}
	paths := []string{source, alias}
	caseAlias := filepath.Join(root, "localgitsource")
	if _, err := os.Stat(caseAlias); err == nil {
		paths = append(paths, caseAlias)
	}
	for _, name := range paths {
		target := filepath.Join(name, "child", "backup")
		if _, _, err := snapshotPaths(source, target); err == nil || !strings.Contains(err.Error(), "inside the source directory") {
			t.Fatalf("nested destination was not rejected for %q: %v", target, err)
		}
	}
	if _, _, err := snapshotPaths(source, filepath.Join(root, "outside")); err != nil {
		t.Fatal("unrelated destination was rejected:", err)
	}
}

func TestBackupAndTokens(t *testing.T) {
	s := testStore(t)
	git, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.createRepo(context.Background(), git, "alice", "repo"); err != nil {
		t.Fatal(err)
	}
	if err = s.createRepo(context.Background(), git, "alice", "other"); err != nil {
		t.Fatal(err)
	}
	record, err := newPasswordRecord("test password works")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.createAccount("alice", record); err != nil {
		t.Fatal(err)
	}
	a := newApp(s, git, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	reader, err := a.createToken("alice", "CI", "read", "alice/repo")
	if err != nil {
		t.Fatal(err)
	}
	write, err := a.createToken("alice", "automation", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(filepath.Join(s.root, metadataFilename))
	if err != nil || strings.Contains(string(state), reader) || strings.Contains(string(state), write) {
		t.Fatal("token plaintext persisted or metadata unreadable")
	}
	connect := func(app *app, path, secret string, expected int) {
		t.Helper()
		r := request(t, app.addr, path)
		r.SetBasicAuth("alice", secret)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("Git authentication status %d, want %d: %s", w.Code, expected, w.Body)
		}
	}
	readPath := "/git/alice/repo.git/info/refs?service=git-upload-pack"
	writePath := "/git/alice/repo.git/info/refs?service=git-receive-pack"
	connect(a, readPath, reader, http.StatusOK)
	connect(a, writePath, reader, http.StatusForbidden)
	connect(a, writePath, write, http.StatusOK)
	connect(a, "/git/alice/other.git/info/refs?service=git-upload-pack", reader, http.StatusUnauthorized)
	target := filepath.Join(t.TempDir(), "backup")
	if err = backupStore(s.root, target); err == nil {
		t.Fatal("backup accepted running store")
	}
	s.close()
	if err = backupStore(s.root, target); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	if err = restoreStore(target, restored); err != nil {
		t.Fatal(err)
	}
	if err = restoreStore(target, restored); err == nil {
		t.Fatal("restore overwrote existing directory")
	}
	out, err := openStore(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer out.close()
	copy := newApp(out, git, a.addr, a.log)
	connect(copy, readPath, reader, http.StatusOK)
	connect(copy, readPath, "test password works", http.StatusOK)
	if err = out.changeState(func(s *serviceState) error {
		for id, token := range s.Tokens {
			if token.Scope == "read" {
				delete(s.Tokens, id)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	connect(copy, readPath, reader, http.StatusUnauthorized)
	if err = os.WriteFile(filepath.Join(target, "files", metadataFilename), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "tampered")
	if err = restoreStore(target, bad); err == nil {
		t.Fatal("restore accepted modified backup")
	}
	if _, err = os.Lstat(bad); !os.IsNotExist(err) {
		t.Fatalf("failed restore published its output: %v", err)
	}
}
