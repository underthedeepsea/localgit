package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type repoPolicy struct {
	Description string   `json:",omitempty"`
	Topics      []string `json:",omitempty"`
	Archived    bool     `json:",omitempty"`
	Members     map[string]string
	Protected   bool
	Issues      []issueRecord
	Pulls       []pullRecord
}

func roleFor(policy *repoPolicy, user, owner string) string {
	if user == "" {
		return ""
	}
	if user == owner {
		return "owner"
	}
	if policy == nil {
		return ""
	}
	return policy.Members[user]
}

func canWrite(role string) bool { return role == "owner" || role == "write" }

func (s *store) repoAccess(user, owner, name string) (string, *repoPolicy, error) {
	state, err := s.readState()
	if err != nil {
		return "", nil, err
	}
	policy := state.Repos[owner+"/"+name]
	return roleFor(policy, user, owner), policy, nil
}

func (s *serviceState) policy(key string) *repoPolicy {
	if s.Repos == nil {
		s.Repos = make(map[string]*repoPolicy)
	}
	policy := s.Repos[key]
	if policy == nil {
		policy = &repoPolicy{}
		s.Repos[key] = policy
	}
	return policy
}

func (repo repository) defaultRef(ctx context.Context) (string, error) {
	output, err := repo.read(ctx, 4096, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", err
	}
	ref := strings.TrimSuffix(string(output), "\n")
	if !strings.HasPrefix(ref, "refs/heads/") {
		return "", errors.New("repository HEAD is not a branch")
	}
	return ref, nil
}

const protectedReceive = `#!/bin/sh
while read -r old new ref
do
    if [ "$ref" = "$LOCALGIT_PROTECTED_REF" ]; then
        echo "Local Git: direct pushes to the protected branch are disabled. Open a pull request." >&2
        exit 1
    fi
done
# receive-pack keeps incoming objects in a quarantine directory under objects.
if [ "$LOCALGIT_MAX_MIB" -gt 0 ]; then
    usage=$(du -sk ./objects) || exit 1
    set -- $usage
    if [ "$1" -gt "$((LOCALGIT_MAX_MIB * 1024))" ]; then
        echo "Orbit: repository object storage exceeds the configured limit." >&2
        exit 1
    fi
fi
exit 0
`

func (s *store) protectedHookPath() (string, error) {
	s.hookOnce.Do(func() {
		s.hookPath = filepath.Join(s.root, "staging", "internal-hooks")
		if err := os.Mkdir(s.hookPath, 0700); err != nil && !os.IsExist(err) {
			s.hookErr = err
			return
		}
		s.hookErr = os.WriteFile(filepath.Join(s.hookPath, "pre-receive"), []byte(protectedReceive), 0700)
	})
	return s.hookPath, s.hookErr
}

func (s *store) repoWriteLock(key string) *sync.Mutex {
	lock, _ := s.writes.LoadOrStore(key, &sync.Mutex{})
	return lock.(*sync.Mutex)
}
