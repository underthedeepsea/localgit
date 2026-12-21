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
	OID      string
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
	Heads []string
	commitSummary
	URL      string
	Snapshot string
}

type codeLine struct {
	Number int
	Text   string
}

type repoBrowser struct {
	Archives    []archiveLink
	Symbols     *symbolIndex
	Markdown    *markdownDocument
	Visual      visualProfile
	Graph       []repoCommit
	Watch, Refs string
	TourURL     string
	Root        string
	Code        string
	History     string
	Newest      string
	HistoryView bool
	DetailView  bool
	Detail      *commitDetail
	Readme      *repoReadme
	Search      *repoSearch
	OID         string
	Branch      string
	BranchName  string
	Branches    []repoLink
	MoreRefs    bool
	Short       string
	Pinned      bool
	Breadcrumbs []repoLink
	Latest      *repoCommit
	Entries     []repoEntry
	Explorer    []*fileNode
	EntryCount  int
	Object      string
	File        string
	FileType    string
	CopyCode    string
	CopyPath    string
	Permalink   string
	Lines       []codeLine
	Notice      string
	Commits     []repoCommit
	Previous    string
	Next        string
	Page        int
}

type repoRequest struct {
	branch, revision, path, query string
	history, commit, find         bool
	page, file                    int
}

func parseRepoRequest(query string) (repoRequest, error) {
	params, err := url.ParseQuery(query)
	if err != nil {
		return repoRequest{}, errObjectMissing
	}
	req := repoRequest{
		branch: params.Get("branch"), revision: params.Get("rev"),
		path: params.Get("path"), history: params.Get("view") == "history",
		commit: params.Get("view") == "commit", find: params.Get("view") == "find",
		query: strings.TrimSpace(params.Get("q")), page: 1,
	}
	if len(req.branch) > 4096 || strings.ContainsRune(req.branch, 0) {
		return repoRequest{}, errObjectMissing
	}
	if view := params.Get("view"); view != "" && (!req.history && !req.commit && !req.find || req.path != "") {
		return repoRequest{}, errObjectMissing
	}
	if utf8.RuneCountInString(req.query) > findQueryLimit || strings.ContainsRune(req.query, 0) || !utf8.ValidString(req.query) ||
		(req.query != "" && !req.find) {
		return repoRequest{}, errObjectMissing
	}
	if value := params.Get("file"); value != "" {
		file, err := strconv.Atoi(value)
		if err != nil || !req.commit || file < 1 || file > diffFileLimit {
			return repoRequest{}, errObjectMissing
		}
		req.file = file
	}
	if (req.commit || req.find) && (req.revision == "" || params.Get("page") != "") {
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
	} else if req.find {
		params.Set("view", "find")
		params.Set("q", req.query)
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
	if len(parts) != 2 || username == "" || !accountName.MatchString(parts[0]) || !validRepoName(parts[1]) {
		a.notFound(w, r, username)
		return
	}
	owner, name := parts[0], parts[1]
	role, policy, err := a.store.repoAccess(username, owner, name)
	if err != nil {
		a.webError(w, err)
		return
	}
	if role == "" {
		a.notFound(w, r, username)
		return
	}
	exists, err := a.store.repoExists(owner, name)
	if err != nil {
		a.webError(w, err)
		return
	}
	if !exists {
		a.notFound(w, r, username)
		return
	}

	root := "/repos/" + owner + "/" + name
	repo := repository{git: a.git, dir: a.store.repoPath(owner, name)}
	params, queryErr := url.ParseQuery(r.URL.RawQuery)
	if r.Method == http.MethodPost {
		if policy != nil && policy.Archived {
			a.lifecycleError(w, r, username, errArchived)
			return
		}
		ok, err := a.store.versionMatches(r.PostForm.Get("version"))
		if err != nil {
			a.webError(w, err)
			return
		}
		if !ok {
			a.lifecycleError(w, r, username, errStaleLifecycle)
			return
		}
	}
	if queryErr == nil {
		if policy != nil && policy.Archived && params.Get("view") != "settings" {
			role = "read"
		}
		switch params.Get("view") {
		case "doc-image":
			serveDocumentImage(w, r, repo, params)
			return
		case "tour":
			a.tourPage(w, r, username, owner, name, root, repo, params)
			return
		case "tip", "journey", "frame":
			a.visualData(w, r, username, repo, params)
			return
		case "compare", "tags", "archive", "release-preview":
			a.repoExtras(w, r, username, owner, name, role, repo, params)
			return
		case "settings", "issues", "pulls":
			a.collabPage(w, r, username, owner, name, role, repo, params)
			return
		}
	}
	if !acceptMethod(w, r, http.MethodGet) {
		return
	}
	req, err := parseRepoRequest(r.URL.RawQuery)
	if err != nil {
		a.notFound(w, r, username)
		return
	}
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
		View: "repo", Title: name, User: username, Owner: owner, Repo: name, Browser: browse, OwnerRole: role == "owner",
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

	target := req
	target.branch, target.revision = selected.Name, oid
	browse := &repoBrowser{
		Root: root, Branch: displayGitName(selected.Name), BranchName: selected.Name,
		Archives: sourceArchives(root, oid),
		MoreRefs: more, Short: oid[:8], OID: oid,
		Pinned: req.revision != "", HistoryView: req.history, DetailView: req.commit, Page: req.page,
		Code:    (repoRequest{branch: selected.Name, revision: oid}).url(root),
		History: (repoRequest{branch: selected.Name, revision: oid, history: true}).url(root),
		Newest:  (repoRequest{branch: selected.Name, history: req.history}).url(root),
	}
	if !browse.Pinned || req.commit {
		browse.History = (repoRequest{branch: selected.Name, history: true}).url(root)
	}
	if !browse.Pinned && req.history {
		browse.Code = (repoRequest{branch: selected.Name}).url(root)
	}
	browse.Watch, browse.Refs = selected.OID, refDigest(branches)
	q := url.Values{"view": {"tour"}}
	if selected.Name != "" {
		q.Set("branch", selected.Name)
	}
	if browse.Pinned {
		q.Set("rev", oid)
	}
	browse.TourURL = root + "?" + q.Encode()
	for _, branch := range branches {
		browse.Branches = append(browse.Branches, repoLink{
			OID: branch.OID, Name: displayGitName(branch.Name), Selected: branch.Name == selected.Name,
			URL: (repoRequest{branch: branch.Name, history: req.history}).url(root),
		})
	}
	if req.find {
		browse.Search, err = repo.findFiles(ctx, root, target)
	} else if req.commit {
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
	if err == nil && !req.find {
		extra, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		browse.Visual = repo.profile(extra, root, oid, len(branches))
		if browse.File != "" {
			browse.Visual.StartPath = req.path
		}
		if req.history {
			repo.populateGraph(extra, browse)
		}
	}
	return browse, err
}

// For paginated history use the corresponding page. A tour always uses
// one bounded graph. Pinned snapshots must never traverse other branch tips.
func (repo repository) populateGraph(ctx context.Context, b *repoBrowser) {
	if !b.HistoryView || (b.Page == 1 && !b.Pinned) {
		revs := []string{"--topo-order", b.OID}
		if !b.Pinned {
			revs = append(revs, "--branches")
		}
		commits, _ := repo.commitLog(ctx, 0, 48, revs)
		for _, entry := range commits {
			b.Graph = append(b.Graph, repoCommit{commitSummary: entry, URL: (repoRequest{revision: entry.OID, commit: true}).url(b.Root)})
		}
	}
	if len(b.Graph) == 0 {
		b.Graph = b.Commits
	}
	for i := range b.Graph {
		for _, branch := range b.Branches {
			if branch.OID == b.Graph[i].OID {
				b.Graph[i].Heads = append(b.Graph[i].Heads, branch.Name)
			}
		}
	}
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
		browse.Permalink = (repoRequest{revision: target.revision, path: target.path}).url(browse.Root)
		if err := repo.browseFile(ctx, browse, entry); err != nil {
			return err
		}
		if entry.Kind == "blob" && len(browse.Lines) > 0 && (isMarkdown(target.path) || strings.HasSuffix(target.path, ".go")) {
			lines := make([]string, len(browse.Lines))
			for i, line := range browse.Lines {
				lines[i] = line.Text
			}
			content := strings.Join(lines, "\n")
			if isMarkdown(target.path) {
				doc := renderDocument(content, browse.Root, target, "readme")
				browse.Markdown = &doc
			} else {
				browse.Symbols = repo.goSymbols(ctx, target, browse.Root, content)
			}
		}
		browse.Explorer = repo.fileExplorer(ctx, browse.Root, target)
		return nil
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
	if target.path == "" && target.page == 1 {
		browse.Readme, err = repo.readme(ctx, browse.Root, target, entries)
		return err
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
