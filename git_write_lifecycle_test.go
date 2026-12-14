package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type brokenGitResponse struct {
	*httptest.ResponseRecorder
	disconnect func()
}

func (w *brokenGitResponse) Write([]byte) (int, error) {
	w.disconnect()
	return 0, io.ErrClosedPipe
}

// gatedGit blocks until the test releases it and records whether its data lock
// descriptor survived exec. A large response requires the server to drain it.
func gatedGit(t *testing.T, body string) (gitTools, string, string, func()) {
	t.Helper()
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	pid := filepath.Join(dir, "pid")
	finished := filepath.Join(dir, "completed")
	path := filepath.Join(dir, "git")
	script := "#!/bin/sh\n" +
		"test -f /dev/fd/3 || exit 11\n" +
		"printf '%s' \"$$\" > \"$TEST_PID\"\n" +
		body +
		": > \"$TEST_FINISHED\"\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	release := func() {
		if err := os.WriteFile(gate, nil, 0600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(release)
	return gitTools{git: path, backend: path, env: []string{
		"TEST_GATE=" + gate, "TEST_PID=" + pid, "TEST_FINISHED=" + finished,
	}}, pid, finished, release
}

func waitDetachedGit(t *testing.T, pidFile string) {
	t.Helper()
	deadline := time.After(4 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		raw, err := os.ReadFile(pidFile)
		if err == nil {
			pid, err := strconv.Atoi(string(raw))
			if err == nil {
				group, err := syscall.Getpgid(pid)
				if err != nil || group != pid {
					t.Fatalf("Git child process group is %d, PID is %d: %v", group, pid, err)
				}
				return
			}
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("Git child did not start with an inherited data lock")
		}
	}
}

func TestReceiveFinishesWhenClientDisconnects(t *testing.T) {
	s := testStore(t)
	g, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.createRepo(context.Background(), g, "alice", "demo"); err != nil {
		t.Fatal(err)
	}
	backend, pid, finished, release := gatedGit(t,
		"printf 'Content-Type: application/x-git-receive-pack-result\\r\\n\\r\\nready'\n"+
			"while test ! -f \"$TEST_GATE\"; do /bin/sleep .02; done\n"+
			"/usr/bin/head -c 262144 /dev/zero\n")
	a := newApp(s, backend, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	secret, err := a.createToken("alice", "fixture", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest(http.MethodPost, "http://"+a.addr+"/git/alice/demo.git/git-receive-pack", strings.NewReader("test request"))
	r.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	r.SetBasicAuth("alice", secret)
	response := &brokenGitResponse{ResponseRecorder: httptest.NewRecorder(), disconnect: cancel}
	done := make(chan struct{})
	go func() {
		a.ServeHTTP(response, r.WithContext(ctx))
		close(done)
	}()
	waitDetachedGit(t, pid)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("response write did not simulate disconnect")
	}
	lock := s.repoWriteLock("alice/demo")
	if lock.TryLock() {
		lock.Unlock()
		t.Fatal("repository unlocked while receive was still running")
	}
	release()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("server did not drain the CGI response and reap the backend")
	}
	if _, err := os.Stat(finished); err != nil {
		t.Fatal("the receive operation did not finish:", err)
	}
	if !lock.TryLock() {
		t.Fatal("repository lock was not released after completion")
	}
	lock.Unlock()
}

func TestMergeRefTransactionWaitsAfterRequestCancellation(t *testing.T) {
	s := testStore(t)
	binary, pid, finished, release := gatedGit(t,
		"while test ! -f \"$TEST_GATE\"; do /bin/sleep .02; done\n/bin/cat >/dev/null\n")
	repo := repository{git: binary, dir: s.root}
	pull := pullRecord{issueRecord: issueRecord{ID: 1}, Base: "main", Head: "feature",
		BaseOID: strings.Repeat("1", 40), HeadOID: strings.Repeat("2", 40)}
	rejected, stop := context.WithCancel(context.Background())
	stop()
	if err := repo.updateMergeRefs(rejected, pull, pull.HeadOID, s.lock); !errors.Is(err, context.Canceled) {
		t.Fatalf("already-canceled request admitted a transaction: %v", err)
	}
	if _, err := os.Stat(pid); !os.IsNotExist(err) {
		t.Fatal("canceled transaction started Git")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- repo.updateMergeRefs(ctx, pull, pull.HeadOID, s.lock) }()
	waitDetachedGit(t, pid)
	cancel()
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("started transaction was interrupted:", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("started transaction did not finish")
	}
	if _, err := os.Stat(finished); err != nil {
		t.Fatal("transaction did not finish:", err)
	}
}
