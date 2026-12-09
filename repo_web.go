package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type repoLink struct {
	Name     string
	URL      string
	Selected bool
}

type repoEntry struct {
	Name  string
	URL   string
	Kind  string
	Label string
}

type repoCommit struct {
	commitSummary
	URL      string
	Snapshot string
}

type codeLine struct {
	Number int
	Text   string
}

type repoBrowser struct {
	Root        string
	Code        string
	History     string
	Newest      string
	HistoryView bool
	DetailView  bool
	Detail      *commitDetail
	Branch      string
	Branches    []repoLink
	MoreRefs    bool
	Short       string
	Pinned      bool
	Breadcrumbs []repoLink
	Latest      *repoCommit
	Entries     []repoEntry
	EntryCount  int
	Object      string
	File        string
	FileType    string
	CopyCode    string
	CopyPath    string
	Lines       []codeLine
	Notice      string
	Commits     []repoCommit
	Previous    string
	Next        string
	Page        int
}

type repoRequest struct {
	branch, revision, path string
	history, commit        bool
	page, file             int
}

func parseRepoRequest(query string) (repoRequest, error) {
	params, err := url.ParseQuery(query)
	if err != nil {
		return repoRequest{}, errObjectMissing
	}
	req := repoRequest{
		branch: params.Get("branch"), revision: params.Get("rev"),
		path: params.Get("path"), history: params.Get("view") == "history",
		commit: params.Get("view") == "commit", page: 1,
	}
	if len(req.branch) > 4096 || strings.ContainsRune(req.branch, 0) {
		return repoRequest{}, errObjectMissing
	}
	if view := params.Get("view"); view != "" && (!req.history && !req.commit || req.path != "") {
		return repoRequest{}, errObjectMissing
	}
	if value := params.Get("file"); value != "" {
		file, err := strconv.Atoi(value)
		if err != nil || !req.commit || file < 1 || file > diffFileLimit {
			return repoRequest{}, errObjectMissing
		}
		req.file = file
	}
	if req.commit && (req.revision == "" || params.Get("page") != "") {
		return repoRequest{}, errObjectMissing
	}
	if req.path != "" {
		if len(req.path) > 4096 || strings.ContainsRune(req.path, 0) {
			return repoRequest{}, errObjectMissing
		}
		for _, segment := range strings.Split(req.path, "/") {
			if segment == "" || segment == "." || segment == ".." {
				return repoRequest{}, errObjectMissing
			}
		}
	}
	if value := params.Get("page"); value != "" {
		page, err := strconv.Atoi(value)
		if err != nil || page < 1 || page > 10000 {
			return repoRequest{}, errObjectMissing
		}
		req.page = page
	}
	return req, nil
}

func (req repoRequest) url(base string) string {
	params := make(url.Values)
	if req.branch != "" {
		params.Set("branch", req.branch)
	}
	if req.revision != "" {
		params.Set("rev", req.revision)
	}
	if req.path != "" {
		params.Set("path", req.path)
	}
	if req.history {
		params.Set("view", "history")
	} else if req.commit {
		params.Set("view", "commit")
	}
	if req.page > 1 {
		params.Set("page", strconv.Itoa(req.page))
	}
	if req.file > 0 {
		params.Set("file", strconv.Itoa(req.file))
	}
	if len(params) == 0 {
		return base
	}
	return base + "?" + params.Encode()
}

func (a *app) repoPage(w http.ResponseWriter, r *http.Request, username string) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/repos/"), "/")
	if len(parts) != 2 || username == "" || parts[0] != username || !validRepoName(parts[1]) {
		a.notFound(w, r, username)
		return
	}
	name := parts[1]
	exists, err := a.store.repoExists(username, name)
	if err != nil {
		a.webError(w, err)
		return
	}
	if !exists {
		a.notFound(w, r, username)
		return
	}

	req, err := parseRepoRequest(r.URL.RawQuery)
	if err != nil {
		a.notFound(w, r, username)
		return
	}
	root := "/repos/" + username + "/" + name
	clone := "http://" + username + "@" + a.addr + "/git/" + username + "/" + name + ".git"
	repo := repository{git: a.git, dir: a.store.repoPath(username, name)}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	browse, err := repo.browse(ctx, root, req)
	if errors.Is(err, errObjectMissing) {
		a.notFound(w, r, username)
		return
	}
	if err != nil {
		a.webError(w, err)
		return
	}
	a.render(w, r, pageData{
		View: "repo", Title: name, User: username, Repo: name, Clone: clone, Browser: browse,
		CloneShell: "git clone '" + clone + "'",
		PushShell:  "git remote add localgit '" + clone + "' &&\n  git push localgit HEAD:refs/heads/main",
	}, http.StatusOK)
}

func (repo repository) browse(ctx context.Context, root string, req repoRequest) (*repoBrowser, error) {
	branches, current, more, err := repo.branches(ctx)
	if err != nil {
		return nil, err
	}
	var selected branchRef
	if req.branch != "" {
		selected, err = repo.branch(ctx, req.branch)
		if err != nil && (!errors.Is(err, errObjectMissing) || req.revision == "") {
			return nil, err
		}
	} else if req.revision == "" {
		selected = current
	}
	oid := selected.OID
	if req.revision != "" {
		oid = req.revision
	}
	if oid == "" && req.path == "" && !req.history && req.page == 1 {
		return nil, nil
	}
	if err := repo.verifyCommit(ctx, oid); err != nil {
		return nil, err
	}

	target := repoRequest{branch: selected.Name, revision: oid, history: req.history, commit: req.commit, path: req.path, page: req.page, file: req.file}
	browse := &repoBrowser{
		Root: root, Branch: displayGitName(selected.Name), MoreRefs: more, Short: oid[:8],
		Pinned: req.revision != "", HistoryView: req.history, DetailView: req.commit, Page: req.page,
		Code:    (repoRequest{branch: selected.Name, revision: oid}).url(root),
		History: (repoRequest{branch: selected.Name, revision: oid, history: true}).url(root),
		Newest:  (repoRequest{branch: selected.Name, history: req.history}).url(root),
	}
	if req.commit {
		browse.History = (repoRequest{branch: selected.Name, history: true}).url(root)
	}
	for _, branch := range branches {
		browse.Branches = append(browse.Branches, repoLink{
			Name: displayGitName(branch.Name), Selected: branch.Name == selected.Name,
			URL: (repoRequest{branch: branch.Name, history: req.history}).url(root),
		})
	}
	if req.commit {
		err = repo.browseCommit(ctx, browse, target)
	} else if req.history {
		err = repo.browseHistory(ctx, browse, target)
	} else {
		err = repo.browseCode(ctx, browse, target)
	}
	if errors.Is(err, errObjectLimit) {
		browse.Notice = "此处的数据超过网页预览限制。"
		err = nil
	}
	return browse, err
}

func (repo repository) browseHistory(ctx context.Context, browse *repoBrowser, target repoRequest) error {
	commits, err := repo.history(ctx, target.revision, (target.page-1)*logPageSize, logPageSize+1)
	if err != nil {
		return err
	}
	if len(commits) == 0 {
		return errObjectMissing
	}
	if len(commits) > logPageSize {
		commits = commits[:logPageSize]
		browse.Next = changePage(target, browse.Root, 1)
	}
	if target.page > 1 {
		browse.Previous = changePage(target, browse.Root, -1)
	}
	for _, commit := range commits {
		browse.Commits = append(browse.Commits, repoCommit{
			commitSummary: commit,
			URL:           (repoRequest{revision: commit.OID, branch: target.branch, commit: true}).url(browse.Root),
			Snapshot:      (repoRequest{revision: commit.OID}).url(browse.Root),
		})
	}
	return nil
}

func (repo repository) browseCode(ctx context.Context, browse *repoBrowser, target repoRequest) error {
	last, err := repo.history(ctx, target.revision, 0, 1)
	if err != nil {
		return err
	}
	if len(last) > 0 {
		browse.Latest = &repoCommit{
			commitSummary: last[0],
			URL:           (repoRequest{revision: target.revision, branch: target.branch, commit: true}).url(browse.Root),
		}
	}
	entry := treeEntry{OID: target.revision, Kind: "tree"}
	if target.path != "" {
		entry, err = repo.findEntry(ctx, target.revision, target.path)
		if err != nil {
			return err
		}
		segments := strings.Split(target.path, "/")
		for i, segment := range segments {
			crumb := repoLink{Name: displayGitName(segment)}
			if i == len(segments)-1 {
				crumb.Selected = true
			} else {
				crumb.URL = (repoRequest{
					branch: target.branch, revision: target.revision, path: strings.Join(segments[:i+1], "/"),
				}).url(browse.Root)
			}
			browse.Breadcrumbs = append(browse.Breadcrumbs, crumb)
		}
	}
	browse.Object = entry.Kind
	if entry.Kind != "tree" {
		if target.page != 1 {
			return errObjectMissing
		}
		return repo.browseFile(ctx, browse, entry)
	}

	entries, err := repo.directory(ctx, entry.OID)
	if err != nil {
		return err
	}
	browse.EntryCount = len(entries)
	start := (target.page - 1) * dirPageSize
	if start >= len(entries) && target.page != 1 {
		return errObjectMissing
	}
	end := start + dirPageSize
	if end < len(entries) {
		browse.Next = changePage(target, browse.Root, 1)
	} else {
		end = len(entries)
	}
	if target.page > 1 {
		browse.Previous = changePage(target, browse.Root, -1)
	}
	for _, entry := range entries[start:end] {
		path := entry.Name
		if target.path != "" {
			path = target.path + "/" + path
		}
		browse.Entries = append(browse.Entries, repoEntry{
			Name: displayGitName(entry.Name), Kind: entry.Kind, Label: entryLabel(entry.Kind),
			URL: (repoRequest{branch: target.branch, revision: target.revision, path: path}).url(browse.Root),
		})
	}
	return nil
}

func (repo repository) browseFile(ctx context.Context, browse *repoBrowser, entry treeEntry) error {
	browse.File = browse.Breadcrumbs[len(browse.Breadcrumbs)-1].Name
	browse.FileType = entryLabel(entry.Kind)
	if utf8.ValidString(entry.Name) {
		browse.CopyPath = base64.StdEncoding.EncodeToString([]byte(entry.Name))
	}
	switch entry.Kind {
	case "blob", "symlink":
		preview, err := repo.blob(ctx, entry.OID)
		if err != nil {
			return err
		}
		browse.Notice, browse.CopyCode = preview.notice, preview.copy
		for i, line := range preview.lines {
			browse.Lines = append(browse.Lines, codeLine{Number: i + 1, Text: line})
		}
	case "commit":
		browse.Notice = "此子模块指向提交 " + entry.OID + "。"
	default:
		browse.Notice = "此 Git 对象无法预览。"
	}
	return nil
}

func entryLabel(kind string) string {
	switch kind {
	case "tree":
		return "目录"
	case "symlink":
		return "符号链接"
	case "commit":
		return "子模块"
	default:
		return "文件"
	}
}

func changePage(target repoRequest, root string, delta int) string {
	target.page += delta
	if target.page > 10000 {
		return ""
	}
	return target.url(root)
}
