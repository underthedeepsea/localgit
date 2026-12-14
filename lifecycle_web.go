package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	errStaleLifecycle = errors.New("仓库或账号状态已变化，请刷新页面并重新确认。")
	errRecipient      = errors.New("请选择另一位已启用的账号接收全部仓库。")
	errArchived       = errors.New("此仓库已归档，取消归档后才能修改。")
	errConfirm        = errors.New("确认内容或当前密码不正确，未执行操作。")
	errInvalidRepo    = errors.New("请填写有效的仓库名。允许小写字母、数字、点、连字符和下划线，最长 64 位。")
	errTopics         = errors.New("描述限 240 个字符。最多 10 个标签，每个标签限 24 个字符。")
	errDefault        = errors.New("请选择仓库中已经存在的分支。")
	errExpired        = errors.New("仓库已过 30 天保留期，无法恢复。")
)

func parseProfile(f url.Values) (string, []string, error) {
	desc := strings.TrimSpace(f.Get("description"))
	raw := f.Get("topics")
	if !utf8.ValidString(desc+raw) || utf8.RuneCountInString(desc) > 240 || strings.IndexFunc(desc, unicode.IsControl) >= 0 {
		return "", nil, errTopics
	}
	var topics []string
	seen := make(map[string]bool)
	for _, v := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' || unicode.IsSpace(r) }) {
		if utf8.RuneCountInString(v) > 24 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return "", nil, errTopics
		}
		if id := strings.ToLower(v); !seen[id] {
			seen[id] = true
			topics = append(topics, v)
		}
	}
	if len(topics) > 10 {
		return "", nil, errTopics
	}
	return desc, topics, nil
}

func (a *app) trashPage(w http.ResponseWriter, r *http.Request, user string) {
	if user == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if !acceptMethod(w, r, http.MethodGet) {
		return
	}
	state, err := a.store.readState()
	if err != nil {
		a.webError(w, err)
		return
	}
	a.render(w, r, pageData{View: "trash", User: user, Title: "回收站", Trash: state.trashItems(user, false, time.Now())}, 200)
}

func (a *app) lifecyclePage(w http.ResponseWriter, r *http.Request, user string) {
	if !acceptMethod(w, r, http.MethodPost) {
		return
	}
	if user == "" {
		a.notFound(w, r, user)
		return
	}
	actor, err := a.store.readAccount(user)
	if err != nil || actor.Disabled {
		a.notFound(w, r, user)
		return
	}
	f := r.PostForm
	action := f.Get("action")
	switch action {
	case "delete", "purge", "rename", "retire":
		match, err := a.authenticate(user, f.Get("current"))
		if err != nil {
			a.webError(w, err)
			return
		}
		value := f.Get("repo")
		if action == "retire" {
			value = f.Get("username")
		}
		if !match || value == "" || value != f.Get("confirm") {
			a.lifecycleError(w, r, user, errConfirm)
			return
		}
	}
	next, err := a.updateLifecycle(r.Context(), user, actor.Admin, f, time.Now())
	if err != nil {
		a.lifecycleError(w, r, user, err)
		return
	}
	if action == "retire" {
		target := f.Get("username")
		a.sessions.invalidate(target)
		if target == user {
			cookie(w, sessionCookie, "", -1)
			cookie(w, csrfCookie, "", -1)
		}
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *app) lifecycleError(w http.ResponseWriter, r *http.Request, user string, err error) {
	msg := ""
	switch {
	case errors.Is(err, errObjectMissing), errors.Is(err, fs.ErrNotExist):
		a.notFound(w, r, user)
		return
	case errors.Is(err, errExists):
		msg = "目标位置存在同名仓库，未覆盖任何数据。请换一个名称或接收账号。"
	case err == errStaleLifecycle, err == errRecipient, err == errArchived, err == errConfirm, err == errInvalidRepo, err == errTopics, err == errDefault, err == errExpired, err == errRepoLimit:
		msg = err.Error()
	default:
		a.webError(w, err)
		return
	}
	a.render(w, r, pageData{View: "lifecycle-error", User: user, Title: "操作未完成", Error: msg}, http.StatusConflict)
}

// All calls run inside the exclusive request gate. Check path ownership again
// against the exact state that will be committed, never against display fields.
func (a *app) updateLifecycle(ctx context.Context, actor string, admin bool, f url.Values, now time.Time) (string, error) {
	s := a.store
	s.metadata.Lock()
	defer s.metadata.Unlock()
	state, err := s.readState()
	if err != nil {
		return "", err
	}
	action, key := f.Get("action"), f.Get("repo")
	if f.Get("version") != strconv.FormatUint(state.TransferVersion, 10) {
		return "", errStaleLifecycle
	}
	adminView := admin && f.Get("source") == "admin"
	var plan diskPlan
	var next string
	switch action {
	case "retire":
		user := f.Get("username")
		if actor != user && !admin {
			return "", errObjectMissing
		}
		count, err := strconv.Atoi(f.Get("owned"))
		if err != nil {
			return "", errStaleLifecycle
		}
		plan, err = s.retireAccount(&state, actor, user, strings.TrimSpace(f.Get("recipient")), count)
		if err != nil {
			return "", err
		}
		next = "/admin?view=users&saved=1"
		if user == actor {
			next = "/login"
		}
	case "restore", "purge":
		id := f.Get("id")
		entry, ok := state.Trash[id]
		owner, name, valid := keyParts(entry.Key)
		if !ok || !valid || !trashID.MatchString(id) || key != entry.Key || (!admin && owner != actor) {
			return "", errObjectMissing
		}
		if action == "purge" {
			plan.Purge = id
			state.logEvent(actor, "彻底删除仓库", key+" · "+shortTrashID(id))
			next = "/trash"
			if adminView {
				next = "/admin?view=trash&saved=1"
			}
		} else {
			if !now.Before(entry.Deleted.Add(retention)) {
				return "", errExpired
			}
			if proposed := strings.TrimSpace(f.Get("name")); proposed != "" {
				name = proposed
			}
			if !validRepoName(name) {
				return "", errInvalidRepo
			}
			if _, err = s.readAccount(owner); err != nil {
				return "", err
			}
			if err = s.checkRepoCount(owner, state.Site.RepoLimit); err != nil {
				return "", err
			}
			dst := owner + "/" + name
			if err = state.attach(dst, entry); err != nil {
				return "", err
			}
			plan.Moves = []diskMove{{".trash/" + id, dst}}
			state.logEvent(actor, "恢复仓库", key+" → "+dst+" · "+shortTrashID(id))
			next = "/repos/" + dst
			if adminView || actor != owner {
				next = "/admin?view=repos&saved=1"
			}
		}
		delete(state.Trash, id)
	default:
		owner, name, valid := keyParts(key)
		if !valid || (actor != owner && !(admin && (action == "archive" || action == "unarchive" || action == "delete"))) {
			return "", errObjectMissing
		}
		ok, err := s.repoExists(owner, name)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errObjectMissing
		}
		p := state.policy(key)
		if p.Archived && action != "unarchive" && action != "delete" {
			return "", errArchived
		}
		next = "/repos/" + key + "?view=settings&saved=1"
		switch action {
		case "profile":
			p.Description, p.Topics, err = parseProfile(f)
			if err != nil {
				return "", err
			}
			state.logEvent(actor, "修改仓库资料", key)
		case "default":
			branch := f.Get("branch")
			if !utf8.ValidString(branch) || strings.IndexByte(branch, 0) >= 0 {
				return "", errDefault
			}
			repo := repository{git: a.git, dir: s.repoPath(owner, name)}
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			ref, err := repo.branch(check, branch)
			if err != nil || repo.verifyCommit(check, ref.OID) != nil {
				return "", errDefault
			}
			plan.Head, plan.Branch = key, branch
			state.logEvent(actor, "切换默认分支", key+" → "+displayGitName(branch))
		case "archive", "unarchive":
			if p.Archived == (action == "archive") {
				return "", errStaleLifecycle
			}
			p.Archived = action == "archive"
			label := "取消归档"
			if p.Archived {
				label = "归档仓库"
			}
			state.logEvent(actor, label, key)
		case "rename":
			newName := strings.TrimSpace(f.Get("name"))
			if !validRepoName(newName) || newName == name {
				return "", errInvalidRepo
			}
			dst := owner + "/" + newName
			rec := state.detach(key)
			if err = state.attach(dst, rec); err != nil {
				return "", err
			}
			plan.Moves = []diskMove{{key, dst}}
			state.logEvent(actor, "重命名仓库", key+" → "+dst)
			next = "/repos/" + dst + "?view=settings&saved=1"
		case "delete":
			move, err := state.trashRepo(actor, key, now)
			if err != nil {
				return "", err
			}
			plan.Moves = []diskMove{move}
			state.logEvent(actor, "移入回收站", key+" · "+shortTrashID(strings.TrimPrefix(move.To, ".trash/")))
			next = "/trash"
		default:
			return "", errObjectMissing
		}
		if adminView || actor != owner {
			next = "/admin?view=repos&saved=1"
			if action == "delete" {
				next = "/admin?view=trash&saved=1"
			}
		}
	}
	if action != "profile" {
		state.TransferVersion++
	}
	// Git authenticates before spooling the request body outside the gate.
	// Publish the new generation only after the disk commit, including a
	// partial commit that requires recovery, and before unlocking the gate.
	err = s.commitPlan(state, plan)
	if action != "profile" {
		a.generation.Add(1)
	}
	if err != nil {
		return "", err
	}
	return next, nil
}

func (s *store) versionMatches(value string) (bool, error) {
	state, err := s.readState()
	if err != nil {
		return false, err
	}
	// Old v0.2.0 forms had no version until the first ownership change.
	return value == fmt.Sprint(state.TransferVersion) || (value == "" && state.TransferVersion == 0), nil
}

type repoControls struct {
	Page     *pageData
	Key      string
	Archived bool
}

func (p *pageData) Controls(key string, archived bool) repoControls {
	return repoControls{p, key, archived}
}

type accountControls struct {
	Page  *pageData
	Name  string
	Owned int
}

func (p *pageData) AccountControls(name string, count int) accountControls {
	return accountControls{p, name, count}
}
