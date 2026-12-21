package main

import (
	"bytes"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed web/*
var assets embed.FS

var pages = template.Must(template.New("page.html").Funcs(template.FuncMap{
	"topicList": func(values []string) string { return strings.Join(values, ", ") },
	"initial": func(name string) string {
		for _, first := range strings.TrimSpace(name) {
			return strings.ToUpper(string(first))
		}
		return "?"
	},
	"isGo": func(name string) bool { return strings.HasSuffix(name, ".go") },
}).ParseFS(assets, "web/*.html"))

type app struct {
	// Administrative writes run between requests. Uploads spool outside this
	// gate, then check the generation before starting Git against a path.
	gate        sync.RWMutex
	xzDownloads chan struct{}
	generation  atomic.Uint64
	store       *store
	git         gitTools
	addr        string
	localAlias  string
	log         *log.Logger
	sessions    sessionStore
}

func newApp(s *store, git gitTools, addr string, logger *log.Logger) *app {
	_, port, _ := net.SplitHostPort(addr)
	return &app{
		xzDownloads: make(chan struct{}, 2),
		store:       s, git: git, addr: addr, localAlias: net.JoinHostPort("localhost", port),
		log: logger, sessions: sessionStore{entries: make(map[[32]byte]session)},
	}
}

// Regular handlers finish all mutations and rendering before committing headers.
// Drop the gate at that point so a slow client cannot hold up account changes.
type pageWriter struct {
	http.ResponseWriter
	unlock func()
}

func (w *pageWriter) release() {
	if w.unlock != nil {
		w.unlock()
		w.unlock = nil
	}
}

func (w *pageWriter) WriteHeader(status int) {
	w.release()
	w.ResponseWriter.WriteHeader(status)
}

func (w *pageWriter) Write(b []byte) (int, error) {
	w.release()
	return w.ResponseWriter.Write(b)
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'self'; connect-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if !strings.EqualFold(r.Host, a.addr) && !strings.EqualFold(r.Host, a.localAlias) {
		http.Error(w, "Invalid host", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/git/") {
		a.gitHTTP(w, r)
		return
	}

	switch r.URL.Path {
	case "/static/markdown.css", "/static/markdown.js", "/static/tour.js", "/static/tour.css", "/static/spatial.js", "/static/spatial.css", "/static/graph.js", "/static/journey.js",
		"/static/prism.js", "/static/pulse.css", "/static/pulse.js", "/static/syntax.js", "/static/replay.js", "/static/directory.js",
		"/static/cinema.css", "/static/cinema.js", "/static/gateway.jpg", "/static/app.css", "/static/app.js",
		"/static/source.js", "/static/calls.css", "/static/calls.js", "/static/call-space.js", "/static/orbit.jpg", "/static/orbit.svg":
		if !acceptMethod(w, r, http.MethodGet) {
			return
		}
		content, err := assets.ReadFile("web/" + strings.TrimPrefix(r.URL.Path, "/static/"))
		if err != nil {
			a.webError(w, err)
			return
		}
		contentType := mime.TypeByExtension(path.Ext(r.URL.Path))
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Write(content)
		return
	}

	if r.Method == http.MethodPost && !readForm(w, r) {
		return
	}
	response := &pageWriter{ResponseWriter: w}
	if r.Method == http.MethodPost && (r.URL.Path == "/lifecycle" || r.URL.Path == "/admin" || r.URL.Path == "/settings/password") {
		a.gate.Lock()
		response.unlock = a.gate.Unlock
	} else {
		a.gate.RLock()
		response.unlock = a.gate.RUnlock
	}
	defer response.release()
	// Streaming archives need the repository path to stay stable until Git exits.
	if !strings.HasPrefix(r.URL.Path, "/repos/") || r.URL.Query().Get("view") != "archive" {
		w = response
	}
	username := a.sessions.user(r)
	if username != "" {
		record, err := a.store.readAccount(username)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.webError(w, err)
			return
		}
		if record.Disabled {
			a.sessions.forget(r)
			username = ""
		}
	}
	switch r.URL.Path {
	case "/trash":
		a.trashPage(w, r, username)
	case "/lifecycle":
		a.lifecyclePage(w, r, username)
	case "/admin":
		a.adminPage(w, r, username)
	case "/settings/password":
		a.passwordPage(w, r, username)
	case "/":
		if !acceptMethod(w, r, http.MethodGet) {
			return
		}
		target := "/login"
		if username != "" {
			target = "/repos"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	case "/settings/tokens":
		a.tokensPage(w, r, username)
	case "/login", "/register":
		if username != "" {
			http.Redirect(w, r, "/repos", http.StatusSeeOther)
			return
		}
		a.authPage(w, r)
	case "/logout":
		if acceptMethod(w, r, http.MethodPost) {
			a.sessions.forget(r)
			cookie(w, sessionCookie, "", -1)
			cookie(w, csrfCookie, "", -1)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}
	case "/repos", "/repos/new":
		if username == "" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.URL.Path == "/repos" {
			if acceptMethod(w, r, http.MethodGet) {
				a.reposPage(w, r, username, "", "", http.StatusOK)
			}
		} else if acceptMethod(w, r, http.MethodPost) {
			a.createRepo(w, r, username)
		}
	default:
		if strings.HasPrefix(r.URL.Path, "/repos/") {
			a.repoPage(w, r, username)
			return
		}
		if acceptMethod(w, r, http.MethodGet) {
			a.notFound(w, r, username)
		}
	}
}

func acceptMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	return false
}

func readForm(w http.ResponseWriter, r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		if !strings.EqualFold(origin, "http://"+r.Host) {
			http.Error(w, "无效的表单来源。", http.StatusForbidden)
			return false
		}
	} else if referrer := r.Referer(); referrer != "" {
		source, err := url.Parse(referrer)
		if err != nil || source.Scheme != "http" || !strings.EqualFold(source.Host, r.Host) {
			http.Error(w, "无效的表单来源。", http.StatusForbidden)
			return false
		}
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/x-www-form-urlencoded" {
		http.Error(w, "无效的表单格式。", http.StatusUnsupportedMediaType)
		return false
	}
	limit := int64(16 << 10)
	// Percent encoding can triple the size of the 8 KiB notes field.
	if view := r.URL.Query().Get("view"); strings.HasPrefix(r.URL.Path, "/repos/") && (view == "tags" || view == "release-preview") {
		limit = 32 << 10
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "无法读取表单。", http.StatusBadRequest)
		return false
	}
	if !validCSRF(r) {
		http.Error(w, "表单已失效，请刷新页面后重试。", http.StatusForbidden)
		return false
	}
	return true
}

type pageData struct {
	Tour           *repoTour
	Version        uint64
	Profile        *repoPolicy
	Profiles       map[string]*repoPolicy
	Trash          []trashItem
	Owned          int
	Saved          bool
	Site           siteSettings
	IsAdmin, First bool
	Admin          *adminView
	View           string
	Title          string
	User           string
	CSRF           string
	Input          string
	Error          string
	Repos          []string
	Shared         []repoLink
	Repo           string
	Clone          string
	CloneShell     string
	PushShell      string
	Browser        *repoBrowser
	Extra          *repoExtraPage
	Tokens         *tokenPage
	RepoRoot       string
	RepoTab        string
	Owner          string
	OwnerRole      bool
	Collab         *collabView
}

func (a *app) render(w http.ResponseWriter, r *http.Request, data pageData, status int) {
	state, err := a.store.readState()
	if err != nil {
		a.webError(w, err)
		return
	}
	data.Site = state.Site.defaults()
	if data.Admin != nil {
		data.Trash = data.Admin.Trash
	}
	data.Version = state.TransferVersion
	data.Saved = r.URL.Query().Get("saved") == "1"
	if data.View == "password" {
		names, err := a.store.listRepos(data.User)
		if err != nil {
			a.webError(w, err)
			return
		}
		data.Owned = len(names) + len(state.trashItems(data.User, false, time.Now()))
	}
	if data.View == "repos" {
		data.Profiles = state.Repos
	}
	if data.User != "" {
		record, err := a.store.readAccount(data.User)
		data.IsAdmin = err == nil && record.Admin && !record.Disabled
	}
	if data.Repo != "" {
		data.Profile = state.Repos[data.Owner+"/"+data.Repo]
		if data.Profile == nil {
			data.Profile = &repoPolicy{}
		}
		data.RepoRoot = "/repos/" + data.Owner + "/" + data.Repo
		data.Clone = "http://" + data.User + "@" + a.addr + "/git/" + data.Owner + "/" + data.Repo + ".git"
		data.OwnerRole = data.User != "" && data.User == data.Owner
		data.RepoTab = "code"
		switch {
		case data.Extra != nil:
			data.RepoTab = data.Extra.View
		case data.Collab != nil:
			data.RepoTab = data.Collab.View

		case data.Browser != nil && (data.Browser.HistoryView || data.Browser.DetailView):
			data.RepoTab = "history"
		case data.Browser == nil:
			data.CloneShell = "git clone '" + data.Clone + "'"
			data.PushShell = "git remote add localgit '" + data.Clone + "' &&\n  git push localgit HEAD:refs/heads/main"
		}
	}
	csrf, err := csrfToken(w, r)
	if err != nil {
		a.webError(w, err)
		return
	}
	data.CSRF = csrf
	var buffer bytes.Buffer
	if err := pages.Execute(&buffer, &data); err != nil {
		a.webError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buffer.WriteTo(w)
}

func (a *app) authPage(w http.ResponseWriter, r *http.Request) {
	data := pageData{View: "login", Title: "登录"}
	if r.URL.Path == "/register" {
		data.View, data.Title = "register", "创建账号"
		state, err := a.store.readState()
		if err != nil {
			a.webError(w, err)
			return
		}
		if state.Site.defaults().Registration != "open" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		users, err := a.store.accountNames()
		if err != nil {
			a.webError(w, err)
			return
		}
		data.First = len(users) == 0
	}
	if r.Method == http.MethodGet {
		a.render(w, r, data, http.StatusOK)
		return
	}
	if !acceptMethod(w, r, http.MethodPost) {
		return
	}
	name, password := strings.TrimSpace(r.PostForm.Get("username")), r.PostForm.Get("password")
	data.Input = name
	if data.View == "login" {
		ok, err := a.authenticate(name, password)
		if err != nil {
			a.webError(w, err)
			return
		}
		if !ok {
			if accountName.MatchString(name) {
				a.audit(name, "登录失败", "网页")
			}
			data.Error = "账号或密码有误。"
			a.render(w, r, data, http.StatusUnauthorized)
			return
		}
	} else {
		switch {
		case !accountName.MatchString(name):
			data.Error = "账号名须为 3–32 个小写字母、数字或连字符，第一个字符须是字母或数字。"
		case len(password) < 12 || len(password) > maxPassword:
			data.Error = "密码长度须为 12–256 字节。"
		}
		if data.Error != "" {
			a.render(w, r, data, http.StatusBadRequest)
			return
		}
		record, err := newPasswordRecord(password)
		if err == nil {
			data.First, err = a.store.register(name, record)
		}
		if errors.Is(err, errExists) {
			data.Error = "该账号名已被使用。"
			a.render(w, r, data, http.StatusConflict)
			return
		}
		if err != nil {
			a.webError(w, err)
			return
		}
	}
	if data.View == "register" {
		action := "注册账号"
		if data.First {
			action = "初始化管理员"
		}
		a.audit(name, action, name)
	}
	if err := a.sessions.start(w, r, name); err != nil {
		a.webError(w, err)
		return
	}
	a.audit(name, "登录", "网页")
	cookie(w, csrfCookie, "", -1)
	http.Redirect(w, r, "/repos", http.StatusSeeOther)
}

func (a *app) reposPage(w http.ResponseWriter, r *http.Request, username, input, message string, status int) {
	repos, err := a.store.listRepos(username)
	if err != nil {
		a.webError(w, err)
		return
	}
	state, err := a.store.readState()
	if err != nil {
		a.webError(w, err)
		return
	}
	var shared []repoLink
	for key, policy := range state.Repos {
		owner, name, valid := keyParts(key)
		if !valid || username == owner || roleFor(policy, username, owner) == "" {
			continue
		}
		if exists, err := a.store.repoExists(owner, name); err != nil {
			a.webError(w, err)
			return
		} else if !exists {
			continue
		}
		shared = append(shared, repoLink{Name: key, URL: "/repos/" + key})
	}
	sort.Slice(shared, func(i, j int) bool { return shared[i].Name < shared[j].Name })
	a.render(w, r, pageData{View: "repos", Title: "我的仓库", User: username, Repos: repos, Shared: shared, Input: input, Error: message}, status)
}

func (a *app) createRepo(w http.ResponseWriter, r *http.Request, username string) {
	name := strings.TrimSpace(r.PostForm.Get("name"))
	if !validRepoName(name) {
		a.reposPage(w, r, username, name, "请输入有效的仓库名，名称最多 64 个字符。", http.StatusBadRequest)
		return
	}
	err := a.store.createRepo(r.Context(), a.git, username, name)
	if errors.Is(err, errRepoLimit) {
		a.reposPage(w, r, username, name, errRepoLimit.Error(), http.StatusConflict)
		return
	}
	if errors.Is(err, errExists) {
		a.reposPage(w, r, username, name, "已有同名仓库。", http.StatusConflict)
		return
	}
	if err != nil {
		a.webError(w, err)
		return
	}
	a.audit(username, "新建仓库", username+"/"+name)
	http.Redirect(w, r, "/repos/"+username+"/"+name, http.StatusSeeOther)
}

func (a *app) notFound(w http.ResponseWriter, r *http.Request, username string) {
	a.render(w, r, pageData{View: "missing", Title: "找不到页面", User: username}, http.StatusNotFound)
}

func (a *app) webError(w http.ResponseWriter, err error) {
	a.log.Print(err)
	http.Error(w, "服务暂时无法完成此操作。", http.StatusInternalServerError)
}
