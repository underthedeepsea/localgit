package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestAdminLifecycle(t *testing.T) {
	s := testStore(t)
	git, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(s, git, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	const pass = "administrator-fixture"
	const replacement = "updated-fixture"
	start := func(name string) (*http.Cookie, *http.Cookie) {
		csrf := responseCookie(t, webRequest(t, a, "GET", "/register", nil), csrfCookie)
		w := webRequest(t, a, "POST", "/register", url.Values{"csrf": {csrf.Value}, "username": {name}, "password": {pass}}, csrf)
		if w.Code != 303 {
			t.Fatalf("registration %s: %d", name, w.Code)
		}
		return responseCookie(t, w, sessionCookie), csrf
	}
	admin, csrf := start("chief")
	bob, other := start("bobby")
	check := func(w *httptest.ResponseRecorder, status int, text string) {
		t.Helper()
		if w.Code != status || !strings.Contains(w.Body.String(), text) {
			t.Fatalf("want %d %q, got %d %s", status, text, w.Code, fmt.Sprintf("%.450s", w.Body.String()))
		}
	}
	post := func(view string, f url.Values, status int) {
		t.Helper()
		f.Set("csrf", csrf.Value)
		check(webRequest(t, a, "POST", "/admin?view="+view, f, csrf, admin), status, "")
	}
	for _, view := range []string{"overview", "users", "repos", "settings", "audit"} {
		path := "/admin?view=" + view
		check(webRequest(t, a, "GET", path, nil, admin), 200, "管理中心")
		check(webRequest(t, a, "GET", path, nil, bob), 404, "找不到页面")
		check(webRequest(t, a, "GET", path, nil), 404, "找不到页面")
	}
	check(webRequest(t, a, "POST", "/admin?view=users", url.Values{"action": {"disable"}}, admin), 403, "")
	check(webRequest(t, a, "POST", "/admin?view=users", url.Values{"action": {"disable"}, "username": {"chief"}, "csrf": {other.Value}}, bob, other), 404, "")
	settings := url.Values{"action": {"settings"}, "site": {"North & Star"}, "repos": {"1"}, "size": {"5"}, "registration": {"admin"}}
	post("settings", settings, 303)
	check(webRequest(t, a, "GET", "/login", nil), 200, "North &amp; Star")
	check(webRequest(t, a, "GET", "/register", nil), 303, "")
	check(webRequest(t, a, "POST", "/register", url.Values{"csrf": {csrf.Value}, "username": {"unauthorized"}, "password": {pass}}, csrf), 303, "")
	if _, err := s.readAccount("unauthorized"); !os.IsNotExist(err) {
		t.Fatal("registration bypass")
	}
	create := url.Values{"action": {"create"}, "username": {"carol"}, "password": {pass}}
	settings.Set("registration", "closed")
	post("settings", settings, 303)
	post("users", create, 400)
	settings.Set("registration", "admin")
	post("settings", settings, 303)
	post("users", create, 303)
	check(webRequest(t, a, "POST", "/repos/new", url.Values{"csrf": {other.Value}, "name": {"sample"}}, bob, other), 303, "")
	check(webRequest(t, a, "POST", "/repos/new", url.Values{"csrf": {other.Value}, "name": {"second"}}, bob, other), 409, "数量上限")
	check(webRequest(t, a, "GET", "/admin?view=repos", nil, admin), 200, "bobby/sample")
	check(webRequest(t, a, "GET", "/repos/bobby/sample", nil, admin), 404, "")
	check(webRequest(t, a, "GET", "/repos/bobby/sample?view=settings", nil, admin), 404, "")
	gitRead := func(name, secret string, code int) {
		t.Helper()
		r := request(t, a.addr, "/git/bobby/sample.git/info/refs?service=git-upload-pack")
		r.SetBasicAuth(name, secret)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		check(w, code, "")
	}
	gitRead("chief", pass, 404)
	secret, err := a.createToken("bobby", "ci", "read", "")
	if err != nil {
		t.Fatal(err)
	}
	change := url.Values{"action": {"disable"}, "username": {"bobby"}, "current": {"incorrect"}}
	post("users", change, 400)
	gitRead("bobby", secret, 200)
	change.Set("current", pass)
	change.Set("username", "chief")
	post("users", change, 400)
	change.Set("username", "bobby")
	post("users", change, 303)
	gitRead("bobby", secret, 401)
	gitRead("bobby", pass, 401)
	check(webRequest(t, a, "GET", "/repos", nil, bob), 303, "")
	change.Set("action", "enable")
	post("users", change, 303)
	gitRead("bobby", secret, 401)
	gitRead("bobby", pass, 200)
	change.Set("action", "reset")
	change.Set("password", pass)
	post("users", change, 400)
	change.Set("password", replacement)
	post("users", change, 303)
	gitRead("bobby", pass, 401)
	gitRead("bobby", replacement, 200)
	f := url.Values{"version": {"0"}, "action": {"transfer"}, "repo": {"bobby/sample"}, "confirm": {"bobby/sample"}, "current": {pass}, "username": {"carol"}}
	post("repos", f, 303)
	check(webRequest(t, a, "GET", "/repos/carol/sample", nil, admin), 404, "")
	gitRead("bobby", replacement, 404)
	if err := s.createRepo(context.Background(), git, "bobby", "sample"); err != nil {
		t.Fatal(err)
	}
	f.Set("username", "chief")
	post("repos", f, 400)
	if exists, err := s.repoExists("bobby", "sample"); err != nil || !exists {
		t.Fatal("stale transfer moved a replacement repository")
	}
	check(webRequest(t, a, "GET", "/admin?view=audit", nil, admin), 200, "转移仓库")
	check(webRequest(t, a, "GET", "/settings/password", nil, admin), 200, "账号设置")
	check(webRequest(t, a, "POST", "/settings/password", url.Values{"csrf": {csrf.Value}, "current": {pass}, "password": {replacement}, "repeat": {replacement}}, admin, csrf), 303, "")
	check(webRequest(t, a, "GET", "/admin", nil, admin), 404, "")
	raw, err := os.ReadFile(filepath.Join(s.root, metadataFilename))
	if err != nil || strings.Contains(string(raw), pass) || strings.Contains(string(raw), secret) || strings.Contains(string(raw), replacement) {
		t.Fatal("invalid metadata or credential in audit")
	}
	s.close()
	backup := filepath.Join(t.TempDir(), "snapshot")
	dest := filepath.Join(t.TempDir(), "restored")
	if err = backupStore(s.root, backup); err != nil {
		t.Fatal(err)
	}
	if err = restoreStore(backup, dest); err != nil {
		t.Fatal(err)
	}
	s2, err := openStore(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.close()
	account, err := s2.readAccount("chief")
	if err != nil || !account.Admin {
		t.Fatal("missing admin")
	}
	st, err := s2.readState()
	if err != nil || st.Site.Name != "North & Star" || len(st.Audit) == 0 {
		t.Fatal("settings and audit missing")
	}
}
func TestConcurrentAdminBootstrap(t *testing.T) {
	s := testStore(t)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if _, err := s.register(fmt.Sprintf("user%d", n), passwordRecord{}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	names, err := s.accountNames()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, name := range names {
		rec, err := s.readAccount(name)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Admin {
			count++
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
}
func TestAdminCLIExistingStore(t *testing.T) {
	s := testStore(t)
	if err := s.createAccount("prior", passwordRecord{}); err != nil {
		t.Fatal(err)
	}
	if first, err := s.register("later", passwordRecord{}); err != nil || first {
		t.Fatal("existing store auto-promoted")
	}
	file := filepath.Join(t.TempDir(), "login")
	args := []string{"-data", s.root, "-user", "admin", "-create", "-credentials", file}
	if err := adminCommand(args); err == nil {
		t.Fatal("admin CLI modified a live store")
	}
	s.close()
	if err := adminCommand(args); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("credentials permissions")
	}
	if err := adminCommand(args); err == nil {
		t.Fatal("duplicate account")
	}
	if err := adminCommand([]string{"-data", s.root, "-user", "later"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"prior", "admin", "later"} {
		r, err := s.readAccount(name)
		if err != nil || r.Admin != (name != "prior") {
			t.Fatal("unexpected admin", name)
		}
	}
}

func TestTransferRecovery(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("renamed=%t", moved), func(t *testing.T) {
			s := testStore(t)
			g, err := findGit()
			if err != nil {
				t.Fatal(err)
			}
			if err = s.createRepo(context.Background(), g, "alice", "demo"); err != nil {
				t.Fatal(err)
			}
			if err = s.createAccount("bobby", passwordRecord{}); err != nil {
				t.Fatal(err)
			}
			if err = s.changeState(func(st *serviceState) error {
				p := st.policy("alice/demo")
				p.Protected = true
				p.Members = map[string]string{"carol": "write", "bobby": "read"}
				p.Issues = []issueRecord{{Title: "test"}}
				st.Tokens = map[string]accessToken{"abc": {Repo: "alice/demo"}}
				st.Releases = map[string]map[string]releaseRecord{"alice/demo": {"v1": {Title: "release"}}}
				st.Moving = &ownershipChange{"alice/demo", "bobby/demo", "chief"}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if moved {
				if err = os.Mkdir(filepath.Dir(s.repoPath("bobby", "demo")), 0700); err != nil {
					t.Fatal(err)
				}
				if err = os.Rename(s.repoPath("alice", "demo"), s.repoPath("bobby", "demo")); err != nil {
					t.Fatal(err)
				}
			}
			s.close()
			after, err := openStore(s.root)
			if err != nil {
				t.Fatal(err)
			}
			defer after.close()
			state, err := after.readState()
			if err != nil {
				t.Fatal(err)
			}
			if moved {
				p := state.Repos["bobby/demo"]
				if p == nil || !p.Protected || len(p.Issues) != 1 || p.Members["carol"] != "write" || p.Members["bobby"] != "" || state.Repos["alice/demo"] != nil || len(state.Tokens) != 0 || state.Releases["bobby/demo"]["v1"].Title != "release" {
					t.Fatal("incomplete metadata transfer")
				}
			} else if state.Repos["alice/demo"] == nil || len(state.Tokens) != 1 {
				t.Fatal("rollback failed")
			}
		})
	}
}

// Admission checks happen twice, around the untrusted network upload.
type pausedUpload struct{ started, release chan struct{} }

func (p *pausedUpload) Read([]byte) (int, error) { close(p.started); <-p.release; return 0, io.EOF }

func TestDisableDuringGitUpload(t *testing.T) {
	s := testStore(t)
	g, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(s, g, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	const pass = "sample-account-password"
	rec, err := newPasswordRecord(pass)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.createAccount("bobby", rec); err != nil {
		t.Fatal(err)
	}
	rec.Admin = true
	if err = s.createAccount("chief", rec); err != nil {
		t.Fatal(err)
	}
	if err = s.createRepo(context.Background(), g, "bobby", "sample"); err != nil {
		t.Fatal(err)
	}
	secret, err := a.createToken("bobby", "test", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	body := &pausedUpload{make(chan struct{}), make(chan struct{})}
	r := httptest.NewRequest("POST", "http://"+a.addr+"/git/bobby/sample.git/git-receive-pack", body)
	r.SetBasicAuth("bobby", secret)
	r.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { a.ServeHTTP(w, r); close(done) }()
	select {
	case <-body.started:
	case <-done:
		t.Fatalf("unexpected Git response: %d", w.Code)
	}
	auth := httptest.NewRecorder()
	if err = a.sessions.start(auth, request(t, a.addr, "/"), "chief"); err != nil {
		t.Fatal(err)
	}
	session := responseCookie(t, auth, sessionCookie)
	csrf := responseCookie(t, webRequest(t, a, "GET", "/admin", nil, session), csrfCookie)
	denied := webRequest(t, a, "POST", "/admin?view=users", url.Values{"action": {"disable"}, "username": {"bobby"}, "current": {pass}, "csrf": {csrf.Value}}, session, csrf)
	close(body.release)
	<-done
	if denied.Code != 303 || w.Code != 409 {
		t.Fatalf("disable=%d, Git=%d", denied.Code, w.Code)
	}
	if ok, _, err := a.gitCredential("bobby", secret, "bobby/sample"); err != nil || ok {
		t.Fatal("revoked token accepted", err)
	}
}
