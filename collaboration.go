package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type discussionNote struct {
	Author, Body, Date          string
	Path, OID, Base, Head, Side string
	PathBytes                   []byte `json:",omitempty"`
	Line                        int
}

func (note *discussionNote) setPath(path string) {
	if utf8.ValidString(path) {
		note.Path, note.PathBytes = path, nil
	} else {
		note.Path, note.PathBytes = "", []byte(path)
	}
}

func (note discussionNote) path() string {
	if len(note.PathBytes) != 0 {
		return string(note.PathBytes)
	}
	return note.Path
}

type issueRecord struct {
	ID                        int
	Title, Body, Author, Date string
	Closed                    bool
	Comments                  []discussionNote
}

type pullRecord struct {
	issueRecord
	Base, Head, BaseOID, HeadOID string
}

type discussionEntry struct {
	ID                int
	Title, State, URL string
}

type noteView struct {
	discussionNote
	URL, DisplayPath string
}

type collabView struct {
	View, Root, URL, Error     string
	CanWrite, Owner, Protected bool
	MoreBranches               bool
	DefaultBranch              string
	Members                    []repoLink
	Branches                   []branchRef
	Items                      []discussionEntry
	Issue                      *issueRecord
	Pull                       *pullRecord
	MergeCommit                string
	Diff                       *commitDetail
	ReviewBase                 string
	Notes                      []noteView
}

var errDiscussionInput = errors.New("请检查标题、内容、分支或行号。")
var errStalePull = errors.New("分支已更新，请先更新比较并重新确认。")
var errMergeConflict = errors.New("两条分支存在合并冲突，目标分支未改动。请在本地解决后推送来源分支。")
var errMergeUnavailable = errors.New("此 Git 版本无法在服务端三方合并。请使用 Git 2.38 或更新版本。")
var errNoCommonBase = errors.New("两条分支没有共同祖先，无法创建合并比较。")

func discussionID(value string) (int, error) {
	if value == "" {
		return 0, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 {
		return 0, errObjectMissing
	}
	return number, nil
}

func entryURL(root, view string, id int) string {
	if id == 0 {
		return extraURL(root, view, nil)
	}
	return extraURL(root, view, url.Values{"id": {strconv.Itoa(id)}})
}

func (a *app) collabPage(w http.ResponseWriter, r *http.Request, user, owner, name, role string, repo repository, params url.Values) {
	view := params.Get("view")
	root := "/repos/" + owner + "/" + name
	key := owner + "/" + name
	id, err := discussionID(params.Get("id"))
	if err != nil || (view == "settings" && role != "owner") {
		a.notFound(w, r, user)
		return
	}
	page := &collabView{View: view, Root: root, URL: entryURL(root, view, id), Owner: role == "owner", CanWrite: canWrite(role)}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !canWrite(role) {
			a.notFound(w, r, user)
			return
		}
		var next int
		next, err = a.editCollaboration(ctx, repo, key, user, owner, view, id, r.PostForm)
		if err == nil {
			action := map[string]string{"member": "变更成员权限", "protect": "调整分支保护", "merge": "合并请求", "create": "创建", "comment": "发表评论", "line-comment": "行内评论", "close": "关闭", "reopen": "重新打开", "refresh": "更新比较"}[r.PostForm.Get("action")]
			target := key
			if view == "settings" {
				if r.PostForm.Get("action") == "member" {
					target += " · " + r.PostForm.Get("username") + " · " + r.PostForm.Get("role")
				} else {
					target += " · " + r.PostForm.Get("enabled")
				}
			} else {
				target += fmt.Sprintf(" · %s #%d", view, next)
			}
			a.audit(user, action, target)
			http.Redirect(w, r, entryURL(root, view, next), http.StatusSeeOther)
			return
		}
		if errors.Is(err, errObjectMissing) {
			a.notFound(w, r, user)
			return
		}
		var message *collabError
		if errors.As(err, &message) {
			page.Error = message.Error()
			status = http.StatusConflict
		} else {
			a.webError(w, err)
			return
		}
	} else if !acceptMethod(w, r, http.MethodGet) {
		return
	}
	state, err := a.store.readState()
	if err != nil {
		a.webError(w, err)
		return
	}
	policy := state.Repos[key]
	if policy == nil {
		policy = &repoPolicy{}
	}
	if roleFor(policy, user, owner) == "" {
		a.notFound(w, r, user)
		return
	}
	err = repo.loadCollab(ctx, page, policy, id, params)
	if errors.Is(err, errObjectMissing) {
		a.notFound(w, r, user)
		return
	}
	if err != nil {
		a.webError(w, err)
		return
	}
	if page.Diff != nil {
		for i := range page.Diff.Diffs {
			file := &page.Diff.Diffs[i]
			file.Review = page.CanWrite && !page.Pull.Closed && page.MergeCommit == ""
			file.addLineNotes(page.Pull, page.ReviewBase, page.Notes)
		}
	}
	a.render(w, r, pageData{View: "collab", Title: name, User: user, Owner: owner, Repo: name, Collab: page}, status)
}

type collabError struct{ message string }

func (e *collabError) Error() string { return e.message }
func userCollab(err error) error     { return &collabError{err.Error()} }

func validDiscussion(value string, limit int) bool {
	return value != "" && utf8.ValidString(value) && len(value) <= limit && !strings.ContainsRune(value, 0)
}

func (a *app) editCollaboration(ctx context.Context, repo repository, key, user, owner, view string, id int, form url.Values) (int, error) {
	action := form.Get("action")
	if view == "settings" || (view == "pulls" && (action == "merge" || action == "close" || action == "reopen" || action == "refresh")) {
		lock := a.store.repoWriteLock(key)
		lock.Lock()
		defer lock.Unlock()
	}
	if view == "pulls" && action == "merge" {
		return id, a.mergeStoredPull(ctx, repo, key, user, owner, id, form)
	}
	returnID := id
	err := a.store.changeState(func(state *serviceState) error {
		policy := state.policy(key)
		if policy.Archived || !canWrite(roleFor(policy, user, owner)) {
			return errObjectMissing
		}
		now := time.Now().UTC().Format(time.RFC3339)
		title, body := strings.TrimSpace(form.Get("title")), strings.TrimSpace(form.Get("body"))
		switch view {
		case "settings":
			if user != owner {
				return errObjectMissing
			}
			return a.changeRepoPolicy(ctx, repo, policy, owner, action, form)
		case "issues":
			if id == 0 && action == "create" {
				if !validDiscussion(title, 480) || len(body) > 8<<10 {
					return userCollab(errDiscussionInput)
				}
				returnID = len(policy.Issues) + 1
				policy.Issues = append(policy.Issues, issueRecord{ID: returnID, Title: title, Body: body, Author: user, Date: now})
				return nil
			}
			if id < 1 || id > len(policy.Issues) {
				return errObjectMissing
			}
			return editIssue(&policy.Issues[id-1], user, now, action, body)
		case "pulls":
			if id == 0 && action == "create" {
				if !validDiscussion(title, 480) || len(body) > 8<<10 {
					return userCollab(errDiscussionInput)
				}
				base, head := form.Get("base"), form.Get("head")
				if base == head {
					return userCollab(errDiscussionInput)
				}
				pull := pullRecord{Base: base, Head: head}
				if err := repo.refreshPull(ctx, &pull); err != nil {
					return err
				}
				returnID = len(policy.Pulls) + 1
				pull.issueRecord = issueRecord{ID: returnID, Title: title, Body: body, Author: user, Date: now}
				if err := repo.pinPull(ctx, pull); err != nil {
					return err
				}
				policy.Pulls = append(policy.Pulls, pull)
				return nil
			}
			if id < 1 || id > len(policy.Pulls) {
				return errObjectMissing
			}
			pull := &policy.Pulls[id-1]
			if merged, err := repo.mergedPull(ctx, id); err != nil {
				return err
			} else if merged != "" {
				return userCollab(errors.New("此合并请求已经合并。"))
			}
			switch action {
			case "refresh":
				if pull.Closed {
					return userCollab(errDiscussionInput)
				}
				if err := repo.refreshPull(ctx, pull); err != nil {
					return err
				}
				return repo.pinPull(ctx, *pull)
			case "line-comment":
				if pull.Closed || !validDiscussion(body, 8<<10) {
					return userCollab(errDiscussionInput)
				}
				if form.Get("base_oid") != pull.BaseOID || form.Get("head_oid") != pull.HeadOID {
					return userCollab(errStalePull)
				}
				note, err := repo.lineComment(ctx, *pull, form)
				if err != nil {
					return err
				}
				note.Author, note.Body, note.Date = user, body, now
				pull.Comments = append(pull.Comments, note)
				return nil
			default:
				return editIssue(&pull.issueRecord, user, now, action, body)
			}
		}
		return errObjectMissing
	})
	return returnID, err
}

func (a *app) mergeStoredPull(ctx context.Context, repo repository, key, user, owner string, id int, form url.Values) error {
	state, err := a.store.readState()
	if err != nil {
		return err
	}
	cfg := state.Repos[key]
	if cfg == nil || cfg.Archived || !canWrite(roleFor(cfg, user, owner)) || id < 1 || id > len(cfg.Pulls) {
		return errObjectMissing
	}
	pull := cfg.Pulls[id-1]
	if pull.Closed {
		return userCollab(errDiscussionInput)
	}
	if merged, err := repo.mergedPull(ctx, id); err != nil {
		return err
	} else if merged != "" {
		return userCollab(errors.New("此合并请求已经合并。"))
	}
	if form.Get("base_oid") != pull.BaseOID || form.Get("head_oid") != pull.HeadOID {
		return userCollab(errStalePull)
	}
	return repo.mergePull(ctx, pull, user, a.store.lock, state.Site.ObjectMiB)
}

func (a *app) changeRepoPolicy(ctx context.Context, repo repository, policy *repoPolicy, owner, action string, form url.Values) error {
	switch action {
	case "member":
		user, role := strings.TrimSpace(form.Get("username")), form.Get("role")
		if user == owner || !accountName.MatchString(user) || (role != "read" && role != "write" && role != "none") {
			return userCollab(errDiscussionInput)
		}
		if role == "none" {
			delete(policy.Members, user)
			return nil
		}
		if _, err := a.store.readAccount(user); errors.Is(err, fs.ErrNotExist) {
			return userCollab(errors.New("该账号还未注册。"))
		} else if err != nil {
			return err
		}
		if policy.Members == nil {
			policy.Members = make(map[string]string)
		}
		policy.Members[user] = role
	case "protect":
		on := form.Get("enabled") == "1"
		if on {
			ref, err := repo.defaultRef(ctx)
			if err != nil {
				return err
			}
			if _, err = repo.branch(ctx, strings.TrimPrefix(ref, "refs/heads/")); errors.Is(err, errObjectMissing) {
				return userCollab(errors.New("先向默认分支推送初始提交，再启用保护。"))
			} else if err != nil {
				return err
			}
			if _, err = a.store.protectedHookPath(); err != nil {
				return err
			}
		}
		policy.Protected = on
	default:
		return userCollab(errDiscussionInput)
	}
	return nil
}

func editIssue(issue *issueRecord, user, now, action, body string) error {
	switch action {
	case "comment":
		if !validDiscussion(body, 8<<10) {
			return userCollab(errDiscussionInput)
		}
		issue.Comments = append(issue.Comments, discussionNote{Author: user, Body: body, Date: now})
	case "close":
		issue.Closed = true
	case "reopen":
		issue.Closed = false
	default:
		return userCollab(errDiscussionInput)
	}
	return nil
}

func (repo repository) loadCollab(ctx context.Context, page *collabView, policy *repoPolicy, id int, params url.Values) error {
	page.Protected = policy.Protected
	switch page.View {
	case "settings":
		branches, _, more, err := repo.branches(ctx)
		page.MoreBranches = more
		if err != nil {
			return err
		}
		for _, branch := range branches {
			if utf8.ValidString(branch.Name) {
				page.Branches = append(page.Branches, branch)
			}
		}
		if ref, err := repo.defaultRef(ctx); err == nil {
			page.DefaultBranch = strings.TrimPrefix(ref, "refs/heads/")
		}
		for user, role := range policy.Members {
			page.Members = append(page.Members, repoLink{Name: user, URL: role})
		}
		sort.Slice(page.Members, func(i, j int) bool { return page.Members[i].Name < page.Members[j].Name })
	case "issues":
		if id > len(policy.Issues) {
			return errObjectMissing
		}
		if id != 0 {
			page.Issue = &policy.Issues[id-1]
			page.addNotes(page.Issue.Comments)
			return nil
		}
		for i := len(policy.Issues) - 1; i >= 0; i-- {
			entry := policy.Issues[i]
			page.Items = append(page.Items, discussionEntry{ID: entry.ID, Title: entry.Title, State: discussionStatus(entry.Closed), URL: entryURL(page.Root, page.View, entry.ID)})
		}
	case "pulls":
		if id > len(policy.Pulls) {
			return errObjectMissing
		}
		if id == 0 {
			var err error
			page.Branches, _, _, err = repo.branches(ctx)
			if err != nil {
				return err
			}
			markers, err := repo.mergeMarkers(ctx)
			if err != nil {
				return err
			}
			for i := len(policy.Pulls) - 1; i >= 0; i-- {
				pull := policy.Pulls[i]
				status := discussionStatus(pull.Closed)
				if markers[pull.ID] != "" {
					status = "已合并"
				}
				page.Items = append(page.Items, discussionEntry{ID: pull.ID, Title: pull.Title, State: status, URL: entryURL(page.Root, page.View, pull.ID)})
			}
			return nil
		}
		pull := &policy.Pulls[id-1]
		page.Pull, page.Issue = pull, &pull.issueRecord
		page.addNotes(pull.Comments)
		merged, err := repo.mergedPull(ctx, id)
		if err != nil {
			return err
		}
		page.MergeCommit = merged
		base, err := repo.prBase(ctx, pull.BaseOID, pull.HeadOID)
		if err != nil {
			return err
		}
		page.ReviewBase = base
		selected, err := discussionID(params.Get("file"))
		if err != nil {
			return err
		}
		page.Diff = &commitDetail{}
		return repo.browseChanges(ctx, page.Diff, base, pull.HeadOID, selected, func(file int) string {
			values := url.Values{"id": {strconv.Itoa(id)}}
			if file > 0 {
				values.Set("file", strconv.Itoa(file))
			}
			return extraURL(page.Root, "pulls", values)
		})
	}
	return nil
}

func (p *collabView) addNotes(notes []discussionNote) {
	for _, note := range notes {
		row := noteView{discussionNote: note}
		if note.Line > 0 {
			path := note.path()
			row.DisplayPath = displayGitName(path)
			row.URL = (repoRequest{revision: note.OID, path: path}).url(p.Root) + fmt.Sprintf("#L%d", note.Line)
		}
		p.Notes = append(p.Notes, row)
	}
}

func discussionStatus(closed bool) string {
	if closed {
		return "已关闭"
	}
	return "进行中"
}
