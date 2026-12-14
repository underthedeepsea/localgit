package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

var (
	accountName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,31}$`)
	repoName    = regexp.MustCompile(`^[a-z0-9]([a-z0-9_.-]{0,62}[a-z0-9_-])?$`)
	tempSuffix  = regexp.MustCompile(`^[0-9]+$`)
	errExists   = errors.New("already exists")
)

func validRepoName(name string) bool {
	return repoName.MatchString(name) && !strings.HasSuffix(name, ".git")
}

type store struct {
	root     string
	lock     *os.File
	accounts sync.Mutex
	repos    sync.Mutex
	metadata sync.Mutex
	writes   sync.Map
	hookOnce sync.Once
	hookErr  error
	hookPath string
}

const storeMarker = ".localgit-v1"
const storeSignature = "Local Git data v1\n"

func openStore(directory string) (*store, error) {
	root, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("data directory %s must be private (chmod 700)", root)
	}

	files, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	marker := false
	for _, file := range files {
		marker = marker || file.Name() == storeMarker
	}
	if len(files) > 0 && !marker {
		return nil, fmt.Errorf("use an empty data directory or an existing Local Git data directory: %s", root)
	}

	lock, err := os.OpenFile(filepath.Join(root, storeMarker), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock data directory %s: %w", root, err)
	}

	s := &store{root: root, lock: lock}
	if err = s.checkSignature(); err != nil {
		s.close()
		return nil, err
	}
	for _, dir := range []string{"accounts", "repos", "staging"} {
		path := filepath.Join(root, dir)
		if err = os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			s.close()
			return nil, err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			s.close()
			return nil, fmt.Errorf("invalid Local Git data subdirectory: %s", path)
		}
	}
	if err = s.cleanStaging(); err != nil {
		s.close()
		return nil, err
	}
	if err = s.recoverPlan(); err != nil {
		s.close()
		return nil, err
	}
	if err = s.recoverTransfer(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *store) checkSignature() error {
	info, err := s.lock.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("invalid Local Git store marker: %s", s.lock.Name())
	}
	signature, err := io.ReadAll(io.LimitReader(s.lock, int64(len(storeSignature)+1)))
	if err != nil {
		return err
	}
	if string(signature) == storeSignature {
		return nil
	}
	files, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	if len(files) != 1 || !strings.HasPrefix(storeSignature, string(signature)) {
		return fmt.Errorf("unrecognized Local Git store marker: %s", s.lock.Name())
	}
	if _, err := s.lock.WriteAt([]byte(storeSignature), 0); err != nil {
		return err
	}
	return s.lock.Sync()
}

func (s *store) close() {
	s.lock.Close()
}

func (s *store) cleanStaging() error {
	dir := filepath.Join(s.root, "staging")
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		prefix, suffix, ok := strings.Cut(name, "-")
		if !ok || (prefix != "account" && prefix != "repo" && prefix != "http" && prefix != "state") || !tempSuffix.MatchString(suffix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) accountPath(name string) string {
	return filepath.Join(s.root, "accounts", name+".json")
}

func (s *store) readAccount(name string) (passwordRecord, error) {
	var record passwordRecord
	if !accountName.MatchString(name) {
		return record, fs.ErrNotExist
	}
	raw, err := os.ReadFile(s.accountPath(name))
	if err != nil {
		return record, err
	}
	err = json.Unmarshal(raw, &record)
	return record, err
}

func (s *store) createAccount(name string, record passwordRecord) error {
	s.accounts.Lock()
	defer s.accounts.Unlock()
	return s.writeAccount(name, record, false)
}

// Creation and replacement share one atomic file write. Callers serialize updates.
func (s *store) writeAccount(name string, record passwordRecord, replace bool) error {
	if !accountName.MatchString(name) {
		return fs.ErrInvalid
	}
	file, err := os.CreateTemp(filepath.Join(s.root, "staging"), "account-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(record)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}

	path := s.accountPath(name)
	if !replace {
		state, err := s.readState()
		if err != nil {
			return err
		}
		if state.Retired[name] {
			return errExists
		}
		if err := checkAbsent(path); err != nil {
			return err
		}
	} else if _, err := s.readAccount(name); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (s *store) repoPath(owner, name string) string {
	return filepath.Join(s.root, "repos", owner, name+".git")
}

func (s *store) repoExists(owner, name string) (bool, error) {
	info, err := os.Stat(s.repoPath(owner, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.IsDir(), err
}

func (s *store) listRepos(owner string) ([]string, error) {
	files, err := os.ReadDir(filepath.Join(s.root, "repos", owner))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var names []string
	for _, file := range files {
		name := strings.TrimSuffix(file.Name(), ".git")
		if file.IsDir() && name != file.Name() && validRepoName(name) {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s *store) createRepo(ctx context.Context, git gitTools, owner, name string) error {
	if !accountName.MatchString(owner) || !validRepoName(name) {
		return fs.ErrInvalid
	}
	path := s.repoPath(owner, name)
	if err := checkAbsent(path); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Join(s.root, "staging"), "repo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	command := git.command(ctx, "init", "--bare", "--quiet", "--initial-branch=main", "--template=", tmp)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("initialize repository: %w: %s", err, output)
	}
	command = git.command(ctx, "--git-dir", tmp, "config", "http.receivepack", "true")
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("configure Git HTTP: %w: %s", err, output)
	}

	s.repos.Lock()
	defer s.repos.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := checkAbsent(path); err != nil {
		return err
	}
	state, err := s.readState()
	if err != nil {
		return err
	}
	if err = s.checkRepoCount(owner, state.Site.RepoLimit); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func checkAbsent(path string) error {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return errExists
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}
