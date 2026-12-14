package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type adminUser struct {
	Owned           int
	Name            string
	Admin, Disabled bool
	Count           int
}
type adminRepo struct {
	Archived         bool
	Key, Owner, Size string
}
type adminView struct {
	Trash                         []trashItem
	TransferVersion               uint64
	View, Error, Success, Storage string
	Users                         []adminUser
	Repos                         []adminRepo
	Events                        []auditEvent
	Disabled, Admins              int
}

func storageKiB(ctx context.Context, path string) (int64, error) {
	output, err := exec.CommandContext(ctx, "du", "-sk", path).Output()
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(output))
	if len(fields) == 0 {
		return 0, fs.ErrInvalid
	}
	return strconv.ParseInt(fields[0], 10, 64)
}
func displaySize(kib int64) string {
	if kib < 1024 {
		return fmt.Sprintf("%d KiB", kib)
	}
	if kib < 1024*1024 {
		return fmt.Sprintf("%.1f MiB", float64(kib)/1024)
	}
	return fmt.Sprintf("%.2f GiB", float64(kib)/(1024*1024))
}

func (s *store) dashboard(ctx context.Context, p *adminView) error {
	state, err := s.readState()
	if err != nil {
		return err
	}
	p.TransferVersion = state.TransferVersion
	if p.View == "trash" {
		p.Trash = state.trashItems("", true, time.Now())
		return nil
	}
	if p.View == "audit" || p.View == "overview" {
		for i := len(state.Audit) - 1; i >= 0; i-- {
			entry := state.Audit[i]
			if when, err := time.Parse(time.RFC3339, entry.Date); err == nil {
				entry.Date = when.Local().Format("2006-01-02 15:04:05")
			}
			p.Events = append(p.Events, entry)
			if p.View == "overview" && len(p.Events) >= 8 {
				break
			}
		}
	}
	if p.View == "audit" || p.View == "settings" {
		return nil
	}
	names, err := s.accountNames()
	if err != nil {
		return err
	}
	deleted := map[string]int{}
	for _, item := range state.Trash {
		owner, _, _ := keyParts(item.Key)
		deleted[owner]++
	}
	var total int64
	for _, name := range names {
		record, err := s.readAccount(name)
		if err != nil {
			return err
		}
		repos, err := s.listRepos(name)
		if err != nil {
			return err
		}
		if record.Disabled {
			p.Disabled++
		}
		if record.Admin {
			p.Admins++
		}
		p.Users = append(p.Users, adminUser{len(repos) + deleted[name], name, record.Admin, record.Disabled, len(repos)})
		if p.View == "users" {
			continue
		}
		for _, repo := range repos {
			size, err := storageKiB(ctx, s.repoPath(name, repo))
			if err != nil {
				return err
			}
			total += size
			policy := state.Repos[name+"/"+repo]
			p.Repos = append(p.Repos, adminRepo{policy != nil && policy.Archived, name + "/" + repo, name, displaySize(size)})
		}
	}
	p.Storage = displaySize(total)
	return nil
}

func (a *app) adminPage(w http.ResponseWriter, r *http.Request, user string) {
	record, err := a.store.readAccount(user)
	if err != nil || user == "" || !record.Admin || record.Disabled {
		a.notFound(w, r, user)
		return
	}
	view := r.URL.Query().Get("view")
	if view == "" {
		view = "overview"
	}
	title := map[string]string{"trash": "全站回收站", "overview": "系统概览", "users": "用户管理", "repos": "仓库管理", "audit": "审计日志", "settings": "系统设置"}[view]
	if title == "" {
		a.notFound(w, r, user)
		return
	}
	p := &adminView{View: view}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		action := r.PostForm.Get("action")
		required := map[string]string{"create": "users", "reset": "users", "disable": "users", "enable": "users", "transfer": "repos", "settings": "settings"}
		if required[action] != view {
			a.notFound(w, r, user)
			return
		}
		message, err := a.updateAdmin(user, action, r.PostForm)
		if err != nil {
			a.webError(w, err)
			return
		}
		if message == "" {
			if action == "disable" || action == "reset" || action == "transfer" {
				a.generation.Add(1)
			}
			http.Redirect(w, r, "/admin?view="+view+"&saved=1", http.StatusSeeOther)
			return
		}
		p.Error = message
		status = http.StatusBadRequest
	} else if !acceptMethod(w, r, http.MethodGet) {
		return
	} else if r.URL.Query().Get("saved") == "1" {
		p.Success = "更改已保存。"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := a.store.dashboard(ctx, p); err != nil {
		a.webError(w, err)
		return
	}
	a.render(w, r, pageData{View: "admin", Title: title, User: user, Admin: p}, status)
}

func validPassword(value string) bool { return len(value) >= 12 && len(value) <= maxPassword }

func (a *app) updateAdmin(actor, action string, f url.Values) (string, error) {
	user := strings.TrimSpace(f.Get("username"))
	password := f.Get("password")
	if action == "transfer" || action == "reset" || action == "disable" {
		ok, err := a.authenticate(actor, f.Get("current"))
		if err != nil {
			return "", err
		}
		if !ok {
			return "管理员密码不正确，未执行操作。", nil
		}
	}
	switch action {
	case "settings":
		title := strings.TrimSpace(f.Get("site"))
		mode := f.Get("registration")
		count, cerr := strconv.Atoi(f.Get("repos"))
		size, serr := strconv.Atoi(f.Get("size"))
		if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > 24 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
			return "站点名称须为 1–24 个可显示字符。", nil
		}
		if mode != "open" && mode != "admin" && mode != "closed" {
			return "请选择有效的注册方式。", nil
		}
		if cerr != nil || count < 0 || count > 100000 || serr != nil || size < 0 || size > 1048576 {
			return "请检查仓库数量和容量上限。", nil
		}
		return "", a.store.changeState(func(s *serviceState) error {
			s.Site = siteSettings{title, mode, count, size}
			s.logEvent(actor, "更新系统设置", fmt.Sprintf("%s · %s · %d 个 / %d MiB", title, mode, count, size))
			return nil
		})
	case "transfer":
		key := f.Get("repo")
		if key == "" || f.Get("confirm") != key {
			return "请完整输入原仓库路径确认转移。", nil
		}
		// Checked under the exclusive administration gate. A repository path
		// can be reused after a transfer, including when the new owner moves it back.
		state, err := a.store.readState()
		if err != nil {
			return "", err
		}
		if f.Get("version") != strconv.FormatUint(state.TransferVersion, 10) {
			return "仓库归属已经变化。请重新核对仓库后再转移。", nil
		}
		err = a.store.transfer(actor, key, user)
		switch {
		case errors.Is(err, errRepoLimit):
			return "新所有者已达到建仓上限。", nil
		case errors.Is(err, errExists):
			return "新所有者已有同名仓库。", nil
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrInvalid):
			return "请检查原仓库并选择另一位已启用的用户。", nil
		}
		return "", err
	case "create":
		state, err := a.store.readState()
		if err != nil {
			return "", err
		}
		if state.Site.Registration == "closed" {
			return "当前暂停新增账号，请先调整注册方式。", nil
		}
		if !accountName.MatchString(user) || !validPassword(password) {
			return "账号名须为 3–32 位小写字母、数字或连字符，首位不能为连字符。密码须为 12–256 字节。", nil
		}
		record, err := newPasswordRecord(password)
		if err != nil {
			return "", err
		}
		if err = a.store.createAccount(user, record); errors.Is(err, errExists) {
			return "该账号名已被使用。", nil
		} else if err != nil {
			return "", err
		}
		a.audit(actor, "创建用户", user)
		return "", nil
	case "reset", "disable", "enable":
		target, err := a.store.readAccount(user)
		if errors.Is(err, fs.ErrNotExist) {
			return "找不到该用户。", nil
		}
		if err != nil {
			return "", err
		}
		if target.Admin || user == actor {
			return "管理员账号受保护，不能在用户列表中修改。", nil
		}
		var label string
		if action == "reset" {
			if !validPassword(password) {
				return "密码须为 12–256 字节。", nil
			}
			if target.matches(password) {
				return "请设置与当前密码不同的新密码。", nil
			}
			next, err := newPasswordRecord(password)
			if err != nil {
				return "", err
			}
			next.Disabled = target.Disabled
			target = next
			label = "重置密码"
		} else {
			target.Disabled = action == "disable"
			label = "启用账号"
			if target.Disabled {
				label = "禁用账号"
			}
		}
		if err = a.replaceAccount(user, target, action != "enable"); err != nil {
			return "", err
		}
		a.audit(actor, label, user)
		return "", nil
	}
	return "无效操作。", nil
}

func (a *app) passwordPage(w http.ResponseWriter, r *http.Request, user string) {
	if user == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	data := pageData{View: "password", Title: "账号设置", User: user}
	if r.Method == http.MethodGet {
		a.render(w, r, data, http.StatusOK)
		return
	}
	if !acceptMethod(w, r, http.MethodPost) {
		return
	}
	current := r.PostForm.Get("current")
	pass := r.PostForm.Get("password")
	valid, err := a.authenticate(user, current)
	if err != nil {
		a.webError(w, err)
		return
	}
	switch {
	case !valid:
		data.Error = "当前密码不正确。"
	case !validPassword(pass) || current == pass:
		data.Error = "新密码须为 12–256 字节，且与原密码不同。"
	case pass != r.PostForm.Get("repeat"):
		data.Error = "两次输入的新密码不一致。"
	default:
		old, err := a.store.readAccount(user)
		if err != nil {
			a.webError(w, err)
			return
		}
		next, err := newPasswordRecord(pass)
		if err != nil {
			a.webError(w, err)
			return
		}
		next.Admin = old.Admin
		if err = a.replaceAccount(user, next, true); err != nil {
			a.webError(w, err)
			return
		}
		a.generation.Add(1)
		a.audit(user, "修改密码", user)
		cookie(w, sessionCookie, "", -1)
		cookie(w, csrfCookie, "", -1)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	a.render(w, r, data, http.StatusBadRequest)
}
