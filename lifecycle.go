package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const retention = 30 * 24 * time.Hour

var trashID = regexp.MustCompile("^[a-f0-9]{32}$")

type trashRecord struct {
	Key, Actor string
	Deleted    time.Time
	Policy     *repoPolicy
	Releases   map[string]releaseRecord
}

type diskMove struct{ From, To string }
type diskPlan struct {
	Moves         []diskMove
	Retire, Purge string
	Head, Branch  string
}

// A single metadata write commits the complete new ownership/authorization
// state together with the remaining filesystem steps. Readers fail closed
// while a plan is outstanding. On restart replay only unfinished steps.
func (s *store) recoverPlan() error {
	state, err := s.rawState()
	if err != nil || state.Pending == nil {
		return err
	}
	if state.Moving != nil {
		return fs.ErrInvalid
	}
	return s.applyPlan(state)
}

func (s *store) diskPath(key string) (string, error) {
	owner, name, ok := keyParts(key)
	if !ok && !(owner == ".trash" && trashID.MatchString(name)) {
		return "", fs.ErrInvalid
	}
	dir := filepath.Join(s.root, "repos", owner)
	info, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err == nil && !info.IsDir() {
		return "", fs.ErrInvalid
	}
	return s.repoPath(owner, name), nil
}

func isDir(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fs.ErrInvalid
	}
	return true, nil
}

func (s *store) applyPlan(state serviceState) error {
	plan := state.Pending
	for _, move := range plan.Moves {
		src, err := s.diskPath(move.From)
		if err != nil {
			return err
		}
		dst, err := s.diskPath(move.To)
		if err != nil {
			return err
		}
		old, err := isDir(src)
		if err != nil {
			return err
		}
		next, err := isDir(dst)
		if err != nil {
			return err
		}
		if old == next {
			return fmt.Errorf("ambiguous repository move %s to %s", move.From, move.To)
		}
		if old {
			if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return err
			}
			if err = os.Rename(src, dst); err != nil {
				return err
			}
		}
	}
	if plan.Head != "" {
		dir, err := s.diskPath(plan.Head)
		if err != nil {
			return err
		}
		git, err := findGit()
		if err != nil {
			return err
		}
		repo := repository{git: git, dir: dir}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err = repo.branch(ctx, plan.Branch); err != nil {
			return err
		}
		if _, err = repo.read(ctx, 4096, "symbolic-ref", "HEAD", "refs/heads/"+plan.Branch); err != nil {
			return err
		}
	}
	if plan.Purge != "" {
		if !trashID.MatchString(plan.Purge) {
			return fs.ErrInvalid
		}
		path, err := s.diskPath(".trash/" + plan.Purge)
		if err != nil {
			return err
		}
		if err = os.RemoveAll(path); err != nil {
			return err
		}
	}
	if plan.Retire != "" {
		if !accountName.MatchString(plan.Retire) || !state.Retired[plan.Retire] {
			return fs.ErrInvalid
		}
		if err := os.Remove(s.accountPath(plan.Retire)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	state.Pending = nil
	return s.saveState(state)
}

// Called under the exclusive request gate and store metadata lock.
func (s *store) commitPlan(state serviceState, plan diskPlan) error {
	for _, m := range plan.Moves {
		src, err := s.diskPath(m.From)
		if err != nil {
			return err
		}
		dst, err := s.diskPath(m.To)
		if err != nil {
			return err
		}
		if ok, err := isDir(src); err != nil {
			return err
		} else if !ok {
			return fs.ErrNotExist
		}
		if err = checkAbsent(dst); err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
	}
	if len(plan.Moves) == 0 && plan.Head == "" && plan.Retire == "" && plan.Purge == "" {
		return s.saveState(state)
	}
	state.Pending = &plan
	if err := s.saveState(state); err != nil {
		return err
	}
	return s.applyPlan(state)
}

func (state *serviceState) revokeScope(key string) {
	for id, t := range state.Tokens {
		if t.Repo == key {
			delete(state.Tokens, id)
		}
	}
}

func (state *serviceState) detach(key string) trashRecord {
	entry := trashRecord{Key: key, Policy: state.Repos[key], Releases: state.Releases[key]}
	delete(state.Repos, key)
	delete(state.Releases, key)
	state.revokeScope(key)
	return entry
}
func (state *serviceState) attach(key string, entry trashRecord) error {
	if state.Repos[key] != nil || state.Releases[key] != nil {
		return errExists
	}
	state.revokeScope(key)
	if entry.Policy != nil {
		if state.Repos == nil {
			state.Repos = make(map[string]*repoPolicy)
		}
		state.Repos[key] = entry.Policy
	}
	if entry.Releases != nil {
		if state.Releases == nil {
			state.Releases = make(map[string]map[string]releaseRecord)
		}
		state.Releases[key] = entry.Releases
	}
	return nil
}

func (state *serviceState) trashRepo(actor, key string, now time.Time) (diskMove, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return diskMove{}, err
	}
	id := hex.EncodeToString(buf[:])
	if state.Trash == nil {
		state.Trash = make(map[string]trashRecord)
	}
	if _, ok := state.Trash[id]; ok {
		return diskMove{}, errExists
	}
	entry := state.detach(key)
	entry.Deleted, entry.Actor = now.UTC(), actor
	state.Trash[id] = entry
	return diskMove{key, ".trash/" + id}, nil
}

func (a *app) expireTrash(now time.Time) error {
	a.gate.Lock()
	defer a.gate.Unlock()
	s := a.store
	s.metadata.Lock()
	defer s.metadata.Unlock()
	state, err := s.readState()
	if err != nil {
		return err
	}
	for id, item := range state.Trash {
		if item.Deleted.IsZero() || now.Before(item.Deleted.Add(retention)) {
			continue
		}
		if !trashID.MatchString(id) {
			return fs.ErrInvalid
		}
		delete(state.Trash, id)
		state.TransferVersion++
		state.logEvent("系统", "回收站到期清理", item.Key+" · "+shortTrashID(id))
		if err = s.commitPlan(state, diskPlan{Purge: id}); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) trashWorker(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			if err := a.expireTrash(now); err != nil {
				a.log.Printf("trash cleanup: %v", err)
			}
		}
	}
}

func shortTrashID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
func (r trashItem) ShortID() string { return shortTrashID(r.ID) }

type trashItem struct {
	ID, Key, Name, Deleted, Expires, Actor string
	Expired                                bool
}

func (state *serviceState) trashItems(user string, all bool, now time.Time) []trashItem {
	var rows []trashItem
	for id, item := range state.Trash {
		owner, name, valid := keyParts(item.Key)
		if !valid || (!all && owner != user) {
			continue
		}
		until := item.Deleted.Add(retention)
		rows = append(rows, trashItem{id, item.Key, name, item.Deleted.Local().Format("2006-01-02 15:04:05"), until.Local().Format("2006-01-02 15:04:05"), item.Actor, !now.Before(until)})
	}
	sort.Slice(rows, func(i, j int) bool { return state.Trash[rows[i].ID].Deleted.After(state.Trash[rows[j].ID].Deleted) })
	return rows
}

func removeMember(policy *repoPolicy, user string) {
	if policy != nil {
		delete(policy.Members, user)
	}
}

func (s *store) retireAccount(state *serviceState, actor, user, to string, expected int) (diskPlan, error) {
	target, err := s.readAccount(user)
	if err != nil || target.Admin || !accountName.MatchString(user) {
		return diskPlan{}, errObjectMissing
	}
	names, err := s.listRepos(user)
	if err != nil {
		return diskPlan{}, err
	}
	total := len(names) + len(state.trashItems(user, false, time.Now()))
	if total != expected {
		return diskPlan{}, errStaleLifecycle
	}
	if total > 0 {
		account, err := s.readAccount(to)
		if err != nil || to == user || account.Disabled {
			return diskPlan{}, errRecipient
		}
		if state.Site.RepoLimit > 0 && len(names) > 0 {
			existing, err := s.listRepos(to)
			if err != nil {
				return diskPlan{}, err
			}
			if len(existing)+len(names) > state.Site.RepoLimit {
				return diskPlan{}, errRepoLimit
			}
		}
	}
	plan := diskPlan{Retire: user}
	for _, name := range names {
		from, dst := user+"/"+name, to+"/"+name
		item := state.detach(from)
		removeMember(item.Policy, to)
		if err = state.attach(dst, item); err != nil {
			return diskPlan{}, err
		}
		plan.Moves = append(plan.Moves, diskMove{from, dst})
		state.logEvent(actor, "注销移交", from+" → "+dst)
	}
	for _, policy := range state.Repos {
		removeMember(policy, user)
	}
	for id, rec := range state.Trash {
		removeMember(rec.Policy, user)
		if strings.HasPrefix(rec.Key, user+"/") {
			removeMember(rec.Policy, to)
			old := rec.Key
			rec.Key = to + "/" + strings.TrimPrefix(old, user+"/")
			state.Trash[id] = rec
			state.logEvent(actor, "移交回收站仓库", old+" → "+rec.Key+" · "+shortTrashID(id))
		}
	}
	for id, t := range state.Tokens {
		if t.User == user {
			delete(state.Tokens, id)
		}
	}
	if state.Retired == nil {
		state.Retired = make(map[string]bool)
	}
	state.Retired[user] = true
	state.logEvent(actor, "注销账号", user)
	return plan, nil
}
