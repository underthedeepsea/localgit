package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type siteSettings struct {
	Name, Registration   string
	RepoLimit, ObjectMiB int
}

func (s siteSettings) defaults() siteSettings {
	if s.Name == "" {
		s.Name = "Orbit"
	}
	if s.Registration == "" {
		s.Registration = "open"
	}
	return s
}

type auditEvent struct {
	Date, Actor, Action, Target string
}

func (state *serviceState) logEvent(actor, action, target string) {
	if len(state.Audit) >= 500 {
		state.Audit = state.Audit[len(state.Audit)-499:]
	}
	state.Audit = append(state.Audit, auditEvent{time.Now().UTC().Format(time.RFC3339), actor, action, target})
}

func (a *app) audit(actor, action, target string) {
	err := a.store.changeState(func(state *serviceState) error {
		state.logEvent(actor, action, target)
		return nil
	})
	if err != nil {
		a.log.Printf("record activity: %v", err)
	}
}

func (s *store) accountNames() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "accounts"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if name := strings.TrimSuffix(e.Name(), ".json"); name != e.Name() && accountName.MatchString(name) {
			if !e.Type().IsRegular() {
				return nil, fs.ErrInvalid
			}
			names = append(names, name)
		}
	}
	return names, nil
}

// Existing installations are never promoted implicitly. The data lock keeps the
// CLI mutually exclusive with the service, backup, and another administrator.
func adminCommand(args []string) error {
	flags := flag.NewFlagSet("admin", flag.ContinueOnError)
	dir := flags.String("data", "./data", "service data directory")
	user := flags.String("user", "", "existing account to promote, or new name with -create")
	create := flags.Bool("create", false, "create a new account with a generated password")
	output := flags.String("credentials", "", "new local file for initial credentials (required with -create)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !accountName.MatchString(*user) || *create != (*output != "") {
		return errors.New("use admin -user NAME [-create -credentials NEW_FILE] [-data DIR]")
	}
	s, err := openStore(*dir)
	if err != nil {
		return err
	}
	defer s.close()
	action := "授予管理员权限"
	if *create {
		if err := checkAbsent(s.accountPath(*user)); err != nil {
			return err
		}
		pass, err := token()
		if err != nil {
			return err
		}
		record, err := newPasswordRecord(pass)
		if err != nil {
			return err
		}
		record.Admin = true
		abs, err := filepath.Abs(*output)
		if err != nil {
			return err
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return err
		}
		root, err := filepath.EvalSymlinks(s.root)
		if err != nil {
			return err
		}
		if parent == root || strings.HasPrefix(parent, root+string(os.PathSeparator)) {
			return errors.New("choose a private credential file outside the service data directory")
		}
		file, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(file, "Orbit · 本机管理员\n账号  %s\n初始密码  %s\n登录后请在「账号设置」修改密码并妥善保管。\n", *user, pass); err == nil {
			err = file.Sync()
		}
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = s.createAccount(*user, record)
		}
		if err != nil {
			os.Remove(abs)
			return err
		}
		action = "创建管理员"
	} else {
		record, err := s.readAccount(*user)
		if err != nil {
			return err
		}
		if record.Disabled {
			return errors.New("enable the account first")
		}
		if record.Admin {
			return nil
		}
		record.Admin = true
		if err := s.writeAccount(*user, record, true); err != nil {
			return err
		}
	}
	return s.changeState(func(state *serviceState) error { state.logEvent("CLI", action, *user); return nil })
}

func (s *store) register(name string, record passwordRecord) (bool, error) {
	s.accounts.Lock()
	defer s.accounts.Unlock()
	users, err := s.accountNames()
	if err != nil {
		return false, err
	}
	record.Admin = len(users) == 0
	return record.Admin, s.writeAccount(name, record, false)
}

func (a *app) replaceAccount(user string, record passwordRecord, revoke bool) error {
	if revoke {
		if err := a.store.changeState(func(state *serviceState) error {
			for id, t := range state.Tokens {
				if t.User == user {
					delete(state.Tokens, id)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		a.sessions.invalidate(user)
	}
	return a.store.writeAccount(user, record, true)
}

var errRepoLimit = errors.New("已达到每位用户的仓库数量上限。")

func (s *store) checkRepoCount(owner string, limit int) error {
	if limit <= 0 {
		return nil
	}
	names, err := s.listRepos(owner)
	if err != nil {
		return err
	}
	if len(names) >= limit {
		return errRepoLimit
	}
	return nil
}

// Moving is a write-ahead record. The directory rename is the commit point.
// An interruption before it keeps the old owner. After it we finish the metadata
// change before accepting requests or making an offline backup.
type ownershipChange struct{ From, To, Actor string }

func (s *store) transfer(actor, key, recipient string) error {
	owner, name, ok := keyParts(key)
	if !ok || owner == recipient || !accountName.MatchString(recipient) {
		return fs.ErrInvalid
	}
	account, err := s.readAccount(recipient)
	if err != nil || account.Disabled {
		return fs.ErrInvalid
	}
	dst := recipient + "/" + name
	s.metadata.Lock()
	defer s.metadata.Unlock()
	state, err := s.readState()
	if err != nil {
		return err
	}
	if err = s.checkRepoCount(recipient, state.Site.RepoLimit); err != nil {
		return err
	}
	exists, err := s.repoExists(owner, name)
	if err != nil {
		return err
	}
	if !exists {
		return fs.ErrNotExist
	}
	if err = checkAbsent(s.repoPath(recipient, name)); err != nil {
		return err
	}
	if state.Repos[dst] != nil || state.Releases[dst] != nil {
		return errExists
	}
	// Leave room for longer owner keys, the recovery record and audit entry.
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(encoded) > metadataLimit-2048 {
		return errors.New("not enough metadata space to transfer repository")
	}
	if err = os.MkdirAll(filepath.Dir(s.repoPath(recipient, name)), 0700); err != nil {
		return err
	}
	state.Moving = &ownershipChange{key, dst, actor}
	if err = s.saveState(state); err != nil {
		return err
	}
	if err = os.Rename(s.repoPath(owner, name), s.repoPath(recipient, name)); err != nil {
		state.Moving = nil
		if rollbackErr := s.saveState(state); rollbackErr != nil {
			return rollbackErr
		}
		return err
	}
	return s.finishTransfer(state)
}

func (s *store) recoverTransfer() error {
	state, err := s.rawState()
	if err != nil || state.Moving == nil {
		return err
	}
	move := state.Moving
	owner, name, ok := keyParts(move.From)
	recipient, other, valid := keyParts(move.To)
	if !ok || !valid || name != other || owner == recipient {
		return fs.ErrInvalid
	}
	old, err := s.repoExists(owner, name)
	if err != nil {
		return err
	}
	next, err := s.repoExists(recipient, name)
	if err != nil {
		return err
	}
	if old == next {
		return errors.New("ambiguous repository transfer, check both directories")
	}
	if next {
		return s.finishTransfer(state)
	}
	state.Moving = nil
	return s.saveState(state)
}

func (s *store) finishTransfer(state serviceState) error {
	move := state.Moving
	owner, _, _ := keyParts(move.From)
	recipient, _, _ := keyParts(move.To)
	if policy := state.Repos[move.From]; policy != nil {
		delete(policy.Members, recipient)
		delete(policy.Members, owner)
		state.Repos[move.To] = policy
		delete(state.Repos, move.From)
	}
	if rec := state.Releases[move.From]; rec != nil {
		state.Releases[move.To] = rec
		delete(state.Releases, move.From)
	}
	for id, t := range state.Tokens {
		if t.Repo == move.From || t.Repo == move.To {
			delete(state.Tokens, id)
		}
	}
	state.TransferVersion++
	state.logEvent(move.Actor, "转移仓库", move.From+" → "+move.To)
	state.Moving = nil
	return s.saveState(state)
}
