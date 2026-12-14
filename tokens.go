package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type accessToken struct {
	ID, User, Name, Scope, Repo, Digest, Date string
}

type tokenPage struct {
	Tokens []accessToken
	Secret string
	Error  string
}

func keyParts(key string) (string, string, bool) {
	owner, name, ok := strings.Cut(key, "/")
	return owner, name, ok && accountName.MatchString(owner) && validRepoName(name)
}

func (a *app) tokensPage(w http.ResponseWriter, r *http.Request, user string) {
	if user == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	page := &tokenPage{}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		var err error
		switch r.PostForm.Get("action") {
		case "create":
			page.Secret, err = a.createToken(user, strings.TrimSpace(r.PostForm.Get("name")), r.PostForm.Get("scope"), strings.TrimSpace(r.PostForm.Get("repo")))
		case "revoke":
			err = a.store.changeState(func(s *serviceState) error {
				id := r.PostForm.Get("id")
				token, found := s.Tokens[id]
				if !found || token.User != user {
					return errObjectMissing
				}
				delete(s.Tokens, id)
				return nil
			})
			if err == nil {
				a.audit(user, "撤销令牌", user)
				http.Redirect(w, r, "/settings/tokens", http.StatusSeeOther)
				return
			}
		default:
			err = errObjectMissing
		}
		if errors.Is(err, errObjectMissing) {
			page.Error = "请检查令牌名称、权限范围和仓库路径。"
			status = http.StatusBadRequest
		} else if err != nil {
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
	for _, token := range state.Tokens {
		if token.User == user {
			page.Tokens = append(page.Tokens, token)
		}
	}
	sort.Slice(page.Tokens, func(i, j int) bool { return page.Tokens[i].Date > page.Tokens[j].Date })
	a.render(w, r, pageData{View: "tokens", Title: "访问令牌", User: user, Tokens: page}, status)
}

func (a *app) createToken(user, name, scope, key string) (string, error) {
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || (scope != "read" && scope != "write") {
		return "", errObjectMissing
	}
	if key != "" {
		owner, repo, ok := keyParts(key)
		if !ok {
			return "", errObjectMissing
		}
		role, _, err := a.store.repoAccess(user, owner, repo)
		if err != nil {
			return "", err
		}
		if role == "" || (scope == "write" && !canWrite(role)) {
			return "", errObjectMissing
		}
		found, err := a.store.repoExists(owner, repo)
		if err != nil {
			return "", err
		}
		if !found {
			return "", errObjectMissing
		}
	}
	secret, err := token()
	if err != nil {
		return "", err
	}
	id, err := token()
	if err != nil {
		return "", err
	}
	secret = "lgt_" + secret
	digest := sha256.Sum256([]byte(secret))
	err = a.store.changeState(func(s *serviceState) error {
		if s.Tokens == nil {
			s.Tokens = make(map[string]accessToken)
		}
		s.Tokens[id] = accessToken{ID: id, User: user, Name: name, Scope: scope, Repo: key, Digest: hex.EncodeToString(digest[:]), Date: time.Now().UTC().Format(time.RFC3339Nano)}
		return nil
	})
	if err != nil {
		return "", err
	}
	a.audit(user, "创建令牌", scope+" "+key)
	return secret, nil
}

func (a *app) gitCredential(user, password, key string) (bool, string, error) {
	if strings.HasPrefix(password, "lgt_") && len(password) == 47 {
		state, err := a.store.readState()
		if err != nil {
			return false, "", err
		}
		digest := sha256.Sum256([]byte(password))
		hash := hex.EncodeToString(digest[:])
		for _, entry := range state.Tokens {
			if entry.Digest == hash {
				return entry.User == user && (entry.Repo == "" || entry.Repo == key), entry.Scope, nil
			}
		}
	}
	ok, err := a.authenticate(user, password)
	return ok, "", err
}
