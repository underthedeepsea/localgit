package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const lifePassword = "local testing password"

type lifeFixture struct {
	*app
	t       *testing.T
	cookies map[string][]*http.Cookie
}

func lifeSetup(t *testing.T) *lifeFixture {
	t.Helper()
	g, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	f := &lifeFixture{newApp(s, g, "127.0.0.1:8080", log.New(io.Discard, "", 0)), t, make(map[string][]*http.Cookie)}
	record, err := newPasswordRecord(lifePassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"admin", "alice", "bobby", "carol"} {
		record.Admin = name == "admin"
		if err := s.createAccount(name, record); err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		if err := f.sessions.start(out, request(t, f.addr, "/login"), name); err != nil {
			t.Fatal(err)
		}
		if _, err := csrfToken(out, request(t, f.addr, "/")); err != nil {
			t.Fatal(err)
		}
		f.cookies[name] = []*http.Cookie{responseCookie(t, out, sessionCookie), responseCookie(t, out, csrfCookie)}
	}
	f.create("alice", "demo")
	return f
}
func (f *lifeFixture) create(user, name string) {
	f.t.Helper()
	if err := f.store.createRepo(context.Background(), f.git, user, name); err != nil {
		f.t.Fatal(err)
	}
}
func (f *lifeFixture) state() serviceState {
	f.t.Helper()
	state, err := f.store.readState()
	if err != nil {
		f.t.Fatal(err)
	}
	return state
}
func (f *lifeFixture) call(user, path string, values url.Values, status int, want ...string) string {
	f.t.Helper()
	method := "GET"
	if values != nil {
		method = "POST"
		values.Set("csrf", f.cookies[user][1].Value)
		if !values.Has("version") {
			values.Set("version", strconv.FormatUint(f.state().TransferVersion, 10))
		}
	}
	w := webRequest(f.t, f.app, method, path, values, f.cookies[user]...)
	if w.Code != status {
		f.t.Fatalf("%s %s %s: %d, want %d, %.250s", user, method, path, w.Code, status, w.Body.String())
	}
	for _, s := range want {
		if !strings.Contains(w.Body.String(), s) {
			f.t.Fatalf("missing %q: %s", s, path)
		}
	}
	return w.Body.String()
}
func (f *lifeFixture) action(user, key, action string, status int, fields ...string) {
	f.t.Helper()
	v := url.Values{"repo": {key}, "action": {action}, "current": {lifePassword}, "confirm": {key}}
	for i := 0; i < len(fields); i += 2 {
		v.Set(fields[i], fields[i+1])
	}
	f.call(user, "/lifecycle", v, status)
}
func (f *lifeFixture) gitAccess(user, key, secret, op string, want int) {
	f.t.Helper()
	r := request(f.t, f.addr, "/git/"+key+".git/info/refs?service=git-"+op+"-pack")
	r.SetBasicAuth(user, secret)
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	if w.Code != want {
		f.t.Fatalf("%s %s %s: %d, want %d", user, key, op, w.Code, want)
	}
}
func (f *lifeFixture) trashID(key string) string {
	for id, item := range f.state().Trash {
		if item.Key == key {
			return id
		}
	}
	f.t.Fatal("missing trash item", key)
	return ""
}

func TestLifecycleSettingsAndArchive(t *testing.T) {
	f := lifeSetup(t)
	key := "alice/demo"
	repo := f.store.repoPath("alice", "demo")
	git := func(args ...string) string {
		cmd := f.git.command(context.Background(), append([]string{"--git-dir=" + repo}, args...)...)
		cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=user@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=user@example.invalid")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	tree := git("mktree")
	oid := git("commit-tree", tree, "-m", "sample")
	git("update-ref", "refs/heads/main", oid)
	git("update-ref", "refs/heads/next/preview", oid)
	if err := f.store.changeState(func(st *serviceState) error {
		p := st.policy(key)
		p.Protected = true
		p.Members = map[string]string{"bobby": "write"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.call("alice", "/repos/alice/demo?view=settings", nil, 200, "危险操作区", "默认分支", "next/preview", "仓库资料")
	f.call("admin", "/admin?view=repos", nil, 200, "管理仓库", "归档仓库", "确认移入回收站")
	f.call("admin", "/repos/alice/demo", nil, 404)
	f.action("bobby", key, "profile", 404)
	f.action("admin", key, "profile", 404)
	f.action("alice", key, "profile", 303, "description", "tools <script>alert(1)</script>", "topics", "go, Go，工具")
	f.call("alice", "/repos", nil, 200, "tools &lt;script&gt;")
	f.call("bobby", "/repos/alice/demo", nil, 200, "工具", "tools &lt;script&gt;")
	if len(f.state().Repos[key].Topics) != 2 {
		t.Fatal("topics not deduplicated")
	}
	f.action("alice", key, "default", 409, "branch", "missing")
	f.action("alice", key, "default", 303, "branch", "next/preview")
	if git("symbolic-ref", "HEAD") != "refs/heads/next/preview" || !f.state().Repos[key].Protected {
		t.Fatal("default branch not applied")
	}
	secret, err := f.createToken("bobby", "test", "write", key)
	if err != nil {
		t.Fatal(err)
	}
	f.action("bobby", key, "archive", 404)
	f.action("alice", key, "archive", 303)
	f.gitAccess("alice", key, lifePassword, "receive", 403)
	f.gitAccess("bobby", key, secret, "receive", 403)
	f.gitAccess("bobby", key, secret, "upload", 200)
	f.call("alice", "/repos/alice/demo?view=settings", nil, 200, "已归档", "取消归档")
	for _, view := range []string{"settings", "tags", "issues", "pulls"} {
		f.call("alice", "/repos/alice/demo?view="+view, url.Values{"action": {"create"}}, 409, "已归档")
	}
	f.action("alice", key, "rename", 409, "name", "demo-two")
	f.action("admin", key, "unarchive", 303)
	f.gitAccess("bobby", key, secret, "receive", 200)
	f.action("alice", key, "rename", 409, "name", "../other")
	f.action("alice", key, "rename", 409, "name", "example", "current", "wrong")
	f.action("alice", key, "rename", 303, "name", "example")
	f.call("alice", "/repos/alice/demo", nil, 404)
	f.call("bobby", "/repos/alice/example", nil, 200, "工具")
	f.gitAccess("bobby", key, secret, "upload", 401)
	if !f.state().Repos["alice/example"].Protected {
		t.Fatal("lost protection")
	}
}

func TestTrashIsolationRestoreExpiryAndBackup(t *testing.T) {
	f := lifeSetup(t)
	key := "alice/demo"
	if err := f.store.changeState(func(s *serviceState) error {
		p := s.policy(key)
		p.Members = map[string]string{"bobby": "read"}
		p.Issues = []issueRecord{{Title: "Important"}}
		p.Archived = true
		s.Releases = map[string]map[string]releaseRecord{key: {"v1": {Title: "release"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.action("bobby", key, "delete", 404)
	f.action("alice", key, "delete", 409, "confirm", "demo")
	f.action("alice", key, "delete", 409, "current", "wrong")
	f.call("alice", "/lifecycle", url.Values{"repo": {key}, "action": {"delete"}, "version": {"9"}, "confirm": {key}, "current": {lifePassword}}, 409)
	f.action("alice", key, "delete", 303)
	id := f.trashID(key)
	f.call("alice", "/trash", nil, 200, "alice/demo", id, "恢复仓库")
	f.call("admin", "/admin?view=trash", nil, 200, "alice/demo", id, "彻底删除")
	f.call("bobby", "/trash", nil, 200, "回收站为空")
	f.call("alice", "/repos/alice/demo", nil, 404)
	f.gitAccess("alice", key, lifePassword, "upload", 404)
	f.action("bobby", key, "restore", 404, "id", id)
	f.action("bobby", key, "purge", 404, "id", id)
	f.action("alice", key, "purge", 409, "id", id, "confirm", "wrong")
	f.create("alice", "demo")
	f.action("alice", key, "delete", 409, "version", "0")
	f.call("bobby", "/repos/alice/demo", nil, 404)
	f.action("alice", key, "restore", 409, "id", id)
	f.action("alice", key, "restore", 303, "id", id, "name", "restored")
	state := f.state()
	p := state.Repos["alice/restored"]
	if p == nil || !p.Archived || p.Members["bobby"] != "read" || len(p.Issues) != 1 || state.Releases["alice/restored"]["v1"].Title != "release" {
		t.Fatal("incomplete restore")
	}
	f.action("admin", key, "delete", 303)
	id = f.trashID(key)
	f.action("admin", key, "purge", 303, "id", id)
	if _, err := os.Stat(f.store.repoPath(".trash", id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("purge left data")
	}
	f.action("alice", "alice/restored", "delete", 303)
	id = f.trashID("alice/restored")
	deleted := f.state().Trash[id].Deleted
	f.store.close()
	tmp := t.TempDir()
	if err := backupStore(f.store.root, filepath.Join(tmp, "bak")); err != nil {
		t.Fatal(err)
	}
	if err := restoreStore(filepath.Join(tmp, "bak"), filepath.Join(tmp, "new")); err != nil {
		t.Fatal(err)
	}
	after, err := openStore(filepath.Join(tmp, "new"))
	if err != nil {
		t.Fatal(err)
	}
	defer after.close()
	f.store = after
	if err = f.expireTrash(deleted.Add(retention - time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := after.repoExists(".trash", id); !ok {
		t.Fatal("backup or retention lost repo")
	}
	if err = f.expireTrash(deleted.Add(retention)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := after.repoExists(".trash", id); ok || len(f.state().Trash) != 0 {
		t.Fatal("expiry cleanup failed")
	}
}

func TestAccountHandoffAndRecovery(t *testing.T) {
	f := lifeSetup(t)
	f.create("alice", "second")
	f.create("alice", "trash")
	f.create("carol", "second")
	if err := f.store.changeState(func(st *serviceState) error {
		st.policy("alice/demo").Archived = true
		st.policy("carol/second").Members = map[string]string{"alice": "write"}
		st.policy("alice/trash").Members = map[string]string{"alice": "read", "bobby": "read"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.action("alice", "alice/trash", "delete", 303)
	id := f.trashID("alice/trash")
	secret, err := f.createToken("alice", "old", "read", "")
	if err != nil {
		t.Fatal(err)
	}
	f.call("admin", "/admin?view=users", nil, 200, "注销账号 alice", "3 个仓库")
	f.call("alice", "/settings/password", nil, 200, "注销账号 alice")
	retire := func(actor, target, to string, n, status int) {
		t.Helper()
		f.action(actor, "", "retire", status, "username", target, "confirm", target, "recipient", to, "owned", fmt.Sprint(n))
	}
	retire("bobby", "alice", "bobby", 3, 404)
	retire("admin", "admin", "bobby", 0, 404)
	retire("admin", "alice", "bobby", 2, 409)
	retire("alice", "alice", "carol", 3, 409)
	if ok, _ := f.store.repoExists("carol", "demo"); ok {
		t.Fatal("partial transfer on conflict")
	}
	retire("admin", "alice", "bobby", 3, 303)
	f.call("alice", "/repos", nil, 303)
	f.call("bobby", "/repos/bobby/demo", nil, 200, "已归档")
	state := f.state()
	if _, err := f.store.readAccount("alice"); !os.IsNotExist(err) {
		t.Fatal("account retained")
	}
	if state.Trash[id].Key != "bobby/trash" || len(state.Trash[id].Policy.Members) != 0 || state.Repos["carol/second"].Members["alice"] != "" {
		t.Fatal("membership not cleaned")
	}
	if ok, _, _ := f.gitCredential("alice", secret, "bobby/demo"); ok {
		t.Fatal("token retained")
	}
	if err := f.store.createAccount("alice", passwordRecord{}); !errors.Is(err, errExists) {
		t.Fatal("reclaimed retired identity")
	}
	f.action("bobby", "bobby/trash", "restore", 303, "id", id)
	retire("carol", "carol", "bobby", 1, 409)
	retire("carol", "carol", "admin", 1, 303)
	f.call("carol", "/repos", nil, 303)
}

func TestPendingLifecycleReplay(t *testing.T) {
	f := lifeSetup(t)
	f.create("alice", "other")
	if err := os.Mkdir(filepath.Dir(f.store.repoPath("bobby", "demo")), 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.store.changeState(func(st *serviceState) error {
		st.Pending = &diskPlan{Moves: []diskMove{{"alice/demo", "bobby/demo"}, {"alice/other", "bobby/other"}}, Retire: "alice"}
		st.Retired = map[string]bool{"alice": true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.store.repoPath("alice", "demo"), f.store.repoPath("bobby", "demo")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.readState(); err == nil {
		t.Fatal("in-flight state was exposed")
	}
	f.store.close()
	s, err := openStore(f.store.root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	names, err := s.listRepos("bobby")
	if err != nil || len(names) != 2 {
		t.Fatal("interrupted handoff failed")
	}
	if _, err := s.readAccount("alice"); !os.IsNotExist(err) {
		t.Fatal("stale account")
	}
}

func seedBranches(t *testing.T, f *lifeFixture, names []string) repository {
	repo := repository{git: f.git, dir: f.store.repoPath("alice", "demo")}
	git := func(stdin string, a ...string) string {
		cmd := f.git.command(context.Background(), append([]string{"--git-dir=" + repo.dir}, a...)...)
		cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=Review", "GIT_AUTHOR_EMAIL=user@example.invalid", "GIT_COMMITTER_NAME=Review", "GIT_COMMITTER_EMAIL=user@example.invalid")
		cmd.Stdin = strings.NewReader(stdin)
		o, e := cmd.Output()
		if e != nil {
			t.Fatalf("%v %q %s", e, a, o)
		}
		return strings.TrimSpace(string(o))
	}
	tree := git("", "mktree")
	oid := git("", "commit-tree", tree, "-m", "test")
	var refs strings.Builder
	for _, v := range names {
		fmt.Fprintf(&refs, "create refs/heads/%s %s\n", v, oid)
	}
	git(refs.String(), "update-ref", "--stdin")
	return repo
}
func TestDefaultBranchKeepsUnicodeWhitespace(t *testing.T) {
	f := lifeSetup(t)
	branch := "稳定版\u00a0"
	repo := seedBranches(t, f, []string{"main", branch})
	f.call("alice", "/repos/alice/demo?view=settings", url.Values{"action": {"protect"}, "enabled": {"1"}}, 303)
	f.action("alice", "alice/demo", "default", 303, "branch", branch)
	actual, err := repo.read(context.Background(), 4096, "symbolic-ref", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	read, err := repo.defaultRef(context.Background())
	if err != nil || read != strings.TrimSuffix(string(actual), "\n") {
		t.Errorf("defaultRef() = %q, error %v, git symbolic-ref HEAD = %q", read, err, string(actual))
	}
}
func TestDefaultBranchBeyondFirstPage(t *testing.T) {
	f := lifeSetup(t)
	names := []string{"main", "z-production"}
	for i := 0; i < 201; i++ {
		names = append(names, fmt.Sprintf("feature/%03d", i))
	}
	seedBranches(t, f, names)
	html := f.call("alice", "/repos/alice/demo?view=settings", nil, 200)
	if !strings.Contains(html, "z-production") && !strings.Contains(html, "type=\"text\" name=\"branch\"") {
		t.Error("z-production valid branch cannot be selected in default branch form")
	}
}
func TestProfileEditPreservesUnrelatedIssueForm(t *testing.T) {
	f := lifeSetup(t)
	f.create("bobby", "other")
	old := fmt.Sprint(f.state().TransferVersion)
	f.action("alice", "alice/demo", "profile", 303, "description", "test")
	f.call("bobby", "/repos/bobby/other?view=issues", url.Values{"action": {"create"}, "title": {"should work"}, "version": {old}}, 303)
}

func TestLocalSceneAssets(t *testing.T) {
	f := lifeSetup(t)
	for _, path := range []string{"cinema.js", "cinema.css", "gateway.jpg", "orbit.jpg", "orbit.svg",
		"spatial.css", "spatial.js", "journey.js", "graph.js", "prism.js", "pulse.css", "pulse.js", "source.js", "syntax.js", "replay.js", "directory.js",
		"tour.css", "tour.js", "markdown.css", "markdown.js", "calls.js", "call-space.js", "calls.css"} {
		w := webRequest(t, f.app, http.MethodGet, "/static/"+path, nil)
		if w.Code != http.StatusOK || w.Body.Len() == 0 || w.Header().Get("Content-Type") == "" {
			t.Fatal(path, "not served")
		}
	}
	f.call("alice", "/login", nil, 303)
	f.call("alice", "/repos", nil, 200, "星门晨曦", "全景模式", "暂停动效", "/static/cinema.js")
}
