package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLineCommentPathRoundTrip(t *testing.T) {
	pull := &pullRecord{BaseOID: strings.Repeat("1", 40), HeadOID: strings.Repeat("2", 40)}
	for _, path := range []string{"src/正常.go", "src/raw\xff.go"} {
		record := discussionNote{OID: pull.HeadOID, Base: pull.BaseOID, Head: pull.HeadOID, Side: "new", Line: 7}
		record.setPath(path)
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		var restored discussionNote
		if err := json.Unmarshal(data, &restored); err != nil {
			t.Fatal(err)
		}
		page := &collabView{Root: "/repos/alice/project"}
		page.addNotes([]discussionNote{restored})
		entry := page.Notes[0]
		link, err := url.Parse(entry.URL)
		if err != nil || link.Query().Get("path") != path || link.Fragment != "L7" || entry.DisplayPath != displayGitName(path) {
			t.Fatalf("incorrect restored path %q: %+v, %v", path, entry, err)
		}
		file := &changedFile{commitChange: commitChange{NewPath: path}}
		file.addLineNotes(pull, pull.BaseOID, page.Notes)
		if len(file.NewNotes[7]) != 1 {
			t.Fatalf("could not restore inline matching for %q", path)
		}
	}
}

func TestCollaborationAndThreeWayMerge(t *testing.T) {
	s := testStore(t)
	git, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = s.createRepo(ctx, git, "alice", "demo"); err != nil {
		t.Fatal(err)
	}
	data, err := newPasswordRecord("reader password okay")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.createAccount("reader", data); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := git.command(ctx, append([]string{"-C", dir}, args...)...)
		data, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				t.Fatalf("git %v: %s", args, exit.Stderr)
			}
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.name", "Git Fixture")
	run("config", "user.email", "fixture@example.invalid")
	write("shared.txt", "initial content")
	run("add", "--all")
	run("commit", "-qm", "common")
	common := run("rev-parse", "HEAD")
	run("branch", "feature")
	run("branch", "conflict")
	write("shared.txt", "the base changed")
	run("commit", "-qam", "main changed")
	initialMain := run("rev-parse", "HEAD")
	run("checkout", "-q", "feature")
	write("feature.txt", "independent feature")
	run("add", "--all")
	run("commit", "-qm", "feature change")
	feature := run("rev-parse", "HEAD")
	run("checkout", "-q", "conflict")
	write("shared.txt", "another conflicting change")
	run("commit", "-qam", "conflicting change")
	run("push", "--all", s.repoPath("alice", "demo"))
	repo := repository{git: git, dir: s.repoPath("alice", "demo")}
	a := newApp(s, git, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	const key = "alice/demo"
	edit := func(view string, id int, form url.Values) (int, error) {
		t.Helper()
		return a.editCollaboration(ctx, repo, key, "alice", "alice", view, id, form)
	}
	if _, err = edit("settings", 0, url.Values{"action": {"member"}, "username": {"reader"}, "role": {"read"}}); err != nil {
		t.Fatal(err)
	}
	if role, _, err := s.repoAccess("reader", "alice", "demo"); err != nil || role != "read" {
		t.Fatalf("reader role %q: %v", role, err)
	}
	if _, err = edit("settings", 0, url.Values{"action": {"protect"}, "enabled": {"1"}}); err != nil {
		t.Fatal(err)
	}
	issue, err := edit("issues", 0, url.Values{"action": {"create"}, "title": {"A Git issue"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"comment", "close", "reopen"} {
		if _, err = edit("issues", issue, url.Values{"action": {action}, "body": {"hello"}}); err != nil {
			t.Fatal(err)
		}
	}
	pull, err := edit("pulls", 0, url.Values{"action": {"create"}, "title": {"A regular merge"}, "base": {"main"}, "head": {"feature"}})
	if err != nil {
		t.Fatal(err)
	}
	comment := url.Values{"action": {"line-comment"}, "file": {"1"}, "line": {"1"}, "side": {"new"}, "body": {"A source comment"},
		"base_oid": {initialMain}, "head_oid": {feature}}
	if _, err = edit("pulls", pull, comment); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.readState()
	if err != nil {
		t.Fatal(err)
	}
	note := cfg.Repos[key].Pulls[pull-1].Comments[0]
	if note.Path != "feature.txt" || note.OID != feature || note.Line != 1 {
		t.Fatalf("bad line context: %+v", note)
	}
	if _, err = a.editCollaboration(ctx, repo, key, "reader", "alice", "issues", issue, url.Values{"action": {"close"}}); !errors.Is(err, errObjectMissing) {
		t.Fatalf("reader mutated issue: %v", err)
	}
	form := url.Values{"action": {"merge"}, "base_oid": {initialMain}, "head_oid": {feature}}
	if _, err = edit("pulls", pull, form); err != nil {
		t.Fatal(err)
	}
	merged, err := repo.mergedPull(ctx, pull)
	if err != nil || !validOID(merged) || merged == feature {
		t.Fatalf("unexpected three-way merge %q: %v", merged, err)
	}
	parents, err := repo.commitParents(ctx, merged)
	if err != nil || len(parents) != 2 || parents[0] != initialMain || parents[1] != feature {
		t.Fatalf("incorrect merge parents %v: %v", parents, err)
	}
	for path, want := range map[string]string{"shared.txt": "the base changed", "feature.txt": "independent feature"} {
		found, err := repo.findEntry(ctx, merged, path)
		if err != nil {
			t.Fatal(err)
		}
		preview, err := repo.blob(ctx, found.OID)
		if err != nil || len(preview.lines) != 1 || preview.lines[0] != want {
			t.Fatalf("bad merge content %q: %v", path, err)
		}
	}
	conflict, err := edit("pulls", 0, url.Values{"action": {"create"}, "title": {"A conflicted merge"}, "base": {"main"}, "head": {"conflict"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = s.readState()
	if err != nil {
		t.Fatal(err)
	}
	pending := cfg.Repos[key].Pulls[conflict-1]
	if mb, err := repo.prBase(ctx, pending.BaseOID, pending.HeadOID); err != nil || mb != common {
		t.Fatalf("bad merge base %s: %v", mb, err)
	}
	_, err = edit("pulls", conflict, url.Values{"action": {"merge"}, "base_oid": {pending.BaseOID}, "head_oid": {pending.HeadOID}})
	var failure *collabError
	if !errors.As(err, &failure) || failure.Error() != errMergeConflict.Error() {
		t.Fatalf("missing merge collision: %v", err)
	}
	if now, err := repo.branch(ctx, "main"); err != nil || now.OID != merged {
		t.Fatalf("conflict affected target: %v %v", now, err)
	}
	if marker, err := repo.mergedPull(ctx, conflict); err != nil || marker != "" {
		t.Fatalf("conflicted PR got a merge marker: %q, %v", marker, err)
	}
	if _, err = edit("settings", 0, url.Values{"action": {"member"}, "username": {"reader"}, "role": {"none"}}); err != nil {
		t.Fatal(err)
	}
	w := webRequest(t, a, http.MethodGet, "/repos/alice/demo", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("private code without session: %d", w.Code)
	}
}
