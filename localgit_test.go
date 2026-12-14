package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPasswordHash(t *testing.T) {
	got := passwordHash([]byte("password"), []byte("salt"), 2)
	want := "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"
	if hex.EncodeToString(got[:]) != want {
		t.Fatalf("PBKDF2 vector mismatch: %x", got)
	}
}

func TestStoreRejectsUnrelatedDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "other-service")
	staging := filepath.Join(root, "staging")
	if err := os.MkdirAll(staging, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(staging, "repo-123")
	if err := os.WriteFile(other, []byte("other application's data"), 0600); err != nil {
		t.Fatal(err)
	}
	if opened, err := openStore(root); err == nil {
		opened.close()
		t.Fatal("opened an unrelated nonempty directory")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}

func TestWebAccess(t *testing.T) {
	s := testStore(t)
	a := newApp(s, gitTools{}, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	response := webRequest(t, a, http.MethodGet, "/register", nil)
	csrf := responseCookie(t, response, csrfCookie)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "创建账号") {
		t.Fatalf("register screen: %d %s", response.Code, response.Body)
	}

	data := url.Values{"username": {"alice"}, "password": {"long-test-password"}}
	response = webRequest(t, a, http.MethodPost, "/register", data, csrf)
	if response.Code != http.StatusForbidden {
		t.Fatalf("invalid CSRF: %d", response.Code)
	}
	data.Set("csrf", csrf.Value)
	response = webRequest(t, a, http.MethodPost, "/register", data, csrf)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/repos" {
		t.Fatalf("register: %d %s", response.Code, response.Body)
	}
	session := responseCookie(t, response, sessionCookie)
	response = webRequest(t, a, http.MethodGet, "/repos", nil, session)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "还没有仓库") {
		t.Fatalf("repo screen: %d %s", response.Code, response.Body)
	}
	response = webRequest(t, a, http.MethodGet, "/repos/bobby/repo", nil, session)
	if response.Code != http.StatusNotFound {
		t.Fatalf("other owner's page: %d", response.Code)
	}
	response = webRequest(t, a, http.MethodPost, "/logout", data, csrf, session)
	if response.Code != http.StatusSeeOther || a.sessions.user(request(t, a.addr, "/repos", session)) != "" {
		t.Fatalf("logout: %d", response.Code)
	}
	data.Set("username", "absent")
	response = webRequest(t, a, http.MethodPost, "/login", data, csrf)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unregistered account: %d %s", response.Code, response.Body)
	}
}

func TestRealGitWorkflow(t *testing.T) {
	if testing.Short() {
		t.Skip("Git integration uses an actual loopback listener")
	}
	s := testStore(t)
	g, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(s, g, listener.Addr().String(), log.New(os.Stderr, "", 0))
	var chunked int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") && r.ContentLength < 0 {
			atomic.StoreInt32(&chunked, 1)
		}
		a.ServeHTTP(w, r)
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Close()
		<-served
	})

	const password = "long-test-password"
	for _, username := range []string{"alice", "bobby"} {
		csrf := responseCookie(t, webRequest(t, a, http.MethodGet, "/register", nil), csrfCookie)
		form := url.Values{"username": {username}, "password": {password}, "csrf": {csrf.Value}}
		registered := webRequest(t, a, http.MethodPost, "/register", form, csrf)
		if registered.Code != http.StatusSeeOther {
			t.Fatalf("register %s: %d %s", username, registered.Code, registered.Body)
		}
		session := responseCookie(t, registered, sessionCookie)
		csrf = responseCookie(t, webRequest(t, a, http.MethodGet, "/repos", nil, session), csrfCookie)
		form = url.Values{"name": {"project"}, "csrf": {csrf.Value}}
		created := webRequest(t, a, http.MethodPost, "/repos/new", form, csrf, session)
		if created.Code != http.StatusSeeOther {
			t.Fatalf("create %s's repository: %d %s", username, created.Code, created.Body)
		}
		existing := webRequest(t, a, http.MethodPost, "/repos/new", form, csrf, session)
		if existing.Code != http.StatusConflict {
			t.Fatalf("duplicate repository: %d %s", existing.Code, existing.Body)
		}
	}
	path := "/git/alice/project.git/info/refs?service=git-upload-pack"
	unauthenticated := webRequest(t, a, http.MethodGet, path, nil)
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated Git: %d", unauthenticated.Code)
	}
	for username, want := range map[string]int{"bobby": http.StatusNotFound, "absent": http.StatusUnauthorized} {
		r := request(t, a.addr, path)
		r.SetBasicAuth(username, password)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("Git credential for %s: got %d, want %d", username, w.Code, want)
		}
	}

	root := t.TempDir()
	askpass := filepath.Join(root, "askpass")
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\nprintf '%s\\n' '"+password+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	clientGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(g.git, append([]string{"-c", "credential.helper=", "-c", "protocol.version=2"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(append([]string{}, g.env...), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS="+askpass)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, output, err)
		}
		return string(output)
	}
	origin := "http://alice@" + listener.Addr().String() + "/git/alice/project.git"
	clientGit(root, "init", "-q", "-b", "work", "source")
	source := filepath.Join(root, "source")
	clientGit(source, "config", "user.name", "Test Author")
	clientGit(source, "config", "user.email", "test@example.invalid")
	clientGit(source, "remote", "add", "origin", origin)
	data := make([]byte, 2<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(source, "data.bin")
	if err := os.WriteFile(filename, data, 0600); err != nil {
		t.Fatal(err)
	}
	clientGit(source, "add", "data.bin")
	clientGit(source, "commit", "-qm", "first")
	// Count incoming objects in quarantine before the reference is updated.
	setLimit := func(mib int) {
		t.Helper()
		if err := s.changeState(func(state *serviceState) error {
			state.Site.ObjectMiB = mib
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setLimit(1)
	rejected := exec.Command(g.git, "-c", "credential.helper=", "push", "origin", "HEAD:refs/heads/main")
	rejected.Dir = source
	rejected.Env = append(append([]string{}, g.env...), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS="+askpass)
	if out, err := rejected.CombinedOutput(); err == nil || !strings.Contains(string(out), "storage exceeds") {
		t.Fatalf("quota did not reject oversized push: %v %s", err, out)
	}
	if refs := clientGit(s.repoPath("alice", "project"), "for-each-ref"); refs != "" {
		t.Fatal("quota rejection updated refs")
	}
	setLimit(8)
	clientGit(source, "-c", "http.postBuffer=65536", "push", "origin", "HEAD:refs/heads/main")
	if atomic.LoadInt32(&chunked) == 0 {
		t.Fatal("expected the first push to reach the server as a chunked request")
	}
	clientGit(root, "clone", origin, "check")
	check := filepath.Join(root, "check")
	if branch := clientGit(check, "branch", "--show-current"); strings.TrimSpace(branch) != "main" {
		t.Fatalf("cloned default branch: %q", branch)
	}
	if err := os.WriteFile(filename, []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	clientGit(source, "commit", "-qam", "update")
	clientGit(source, "push", "origin", "HEAD:refs/heads/main")
	clientGit(check, "fetch", "origin")
	clientGit(check, "pull", "--ff-only")
	if received, err := os.ReadFile(filepath.Join(check, "data.bin")); err != nil || string(received) != "updated" {
		t.Fatalf("pulled data: %q, %v", received, err)
	}

	// Reopen the store and require the account and Git refs to remain available.
	if err := server.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.close()
	persisted, err := openStore(s.root)
	if err != nil {
		t.Fatal(err)
	}
	defer persisted.close()
	afterRestart := newApp(persisted, g, a.addr, a.log)
	r := request(t, a.addr, path)
	r.SetBasicAuth("alice", password)
	w := httptest.NewRecorder()
	afterRestart.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("Git state after reopening: %d %s", w.Code, w.Body)
	}
	if got := clientGit(persisted.repoPath("alice", "project"), "show", "refs/heads/main:data.bin"); got != "updated" {
		t.Fatalf("persisted main: %q", got)
	}
}

func testStore(t *testing.T) *store {
	t.Helper()
	s, err := openStore(filepath.Join(t.TempDir(), "storage"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s
}

func request(t *testing.T, host, path string, cookies ...*http.Cookie) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	return r
}

func webRequest(t *testing.T, a *app, method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://"+a.addr+path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://"+a.addr)
	}
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func responseCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == name && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatalf("no %s cookie in response %d: %s", name, w.Code, w.Body)
	return nil
}
