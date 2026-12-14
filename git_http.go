package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const maxGitBody = 2 << 30

type gitTools struct {
	git     string
	backend string
	env     []string
}

func findGit() (gitTools, error) {
	binary, err := exec.LookPath("git")
	if err != nil {
		return gitTools{}, fmt.Errorf("find Git: %w", err)
	}
	g := gitTools{git: binary, env: []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
	}}
	output, err := g.command(context.Background(), "--exec-path").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if detail := strings.TrimSpace(string(exit.Stderr)); detail != "" {
				return gitTools{}, fmt.Errorf("find Git HTTP backend: %w: %s", err, detail)
			}
		}
		return gitTools{}, fmt.Errorf("find Git HTTP backend: %w", err)
	}
	g.backend = filepath.Join(strings.TrimSpace(string(output)), "git-http-backend")
	info, err := os.Stat(g.backend)
	if err != nil {
		return gitTools{}, fmt.Errorf("find git-http-backend: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return gitTools{}, fmt.Errorf("Git HTTP backend is not executable: %s", g.backend)
	}
	return g, nil
}

func (g gitTools) command(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, g.git, args...)
	command.Env = g.env
	return command
}

func (a *app) gitHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/git/"), "/")
	if len(path) < 3 || !accountName.MatchString(path[0]) || !strings.HasSuffix(path[1], ".git") {
		http.NotFound(w, r)
		return
	}
	owner, name := path[0], strings.TrimSuffix(path[1], ".git")
	if !validRepoName(name) {
		http.NotFound(w, r)
		return
	}

	action := strings.Join(path[2:], "/")
	query := r.URL.RawQuery
	switch action {
	case "info/refs":
		if !acceptMethod(w, r, http.MethodGet) {
			return
		}
		if query != "service=git-upload-pack" && query != "service=git-receive-pack" {
			http.NotFound(w, r)
			return
		}
	case "git-upload-pack", "git-receive-pack":
		if !acceptMethod(w, r, http.MethodPost) {
			return
		}
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/x-"+action+"-request" || query != "" {
			http.Error(w, "Unsupported Git request", http.StatusUnsupportedMediaType)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}

	generation := a.generation.Load()
	username, password, ok := r.BasicAuth()
	var scope string
	if ok {
		var err error
		ok, scope, err = a.gitCredential(username, password, owner+"/"+name)
		if err != nil {
			a.gitError(w, err)
			return
		}
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="Local Git", charset="UTF-8"`)
		http.Error(w, "Git authentication required", http.StatusUnauthorized)
		return
	}
	key := owner + "/" + name
	role, policy, err := a.store.repoAccess(username, owner, name)
	if err != nil {
		a.gitError(w, err)
		return
	}
	if role == "" {
		http.NotFound(w, r)
		return
	}
	if policy != nil && policy.Archived && (action == "git-receive-pack" || query == "service=git-receive-pack") {
		http.Error(w, "Repository is archived", http.StatusForbidden)
		return
	}
	if (scope == "read" || !canWrite(role)) && (action == "git-receive-pack" || query == "service=git-receive-pack") {
		http.Error(w, "Git credential is read-only", http.StatusForbidden)
		return
	}
	exists, err := a.store.repoExists(owner, name)
	if err != nil {
		a.gitError(w, err)
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}

	// A private temporary file gives the CGI a known length for both fixed-size
	// and chunked Git requests and bounds the request before starting the backend.
	var file *os.File
	var size int64
	if r.Method == http.MethodPost {
		if r.ContentLength > maxGitBody {
			http.Error(w, "Git request exceeds 2 GiB", http.StatusRequestEntityTooLarge)
			return
		}
		file, err = os.CreateTemp(filepath.Join(a.store.root, "staging"), "http-")
		if err != nil {
			a.gitError(w, err)
			return
		}
		defer os.Remove(file.Name())
		defer file.Close()
		size, err = io.Copy(file, http.MaxBytesReader(w, r.Body, maxGitBody))
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				http.Error(w, "Git request exceeds 2 GiB", http.StatusRequestEntityTooLarge)
			} else {
				a.log.Printf("read Git request: %v", err)
				http.Error(w, "Could not read Git request", http.StatusBadRequest)
			}
			return
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			a.gitError(w, err)
			return
		}
	}

	a.gate.RLock()
	defer a.gate.RUnlock()
	if generation != a.generation.Load() {
		http.Error(w, "Access changed. Retry the operation.", http.StatusConflict)
		return
	}
	var protectedEnv []string
	receive := action == "git-receive-pack"
	if receive {
		lock := a.store.repoWriteLock(key)
		lock.Lock()
		defer lock.Unlock()
		if err := r.Context().Err(); err != nil {
			return
		}
		role, policy, err := a.store.repoAccess(username, owner, name)
		if err != nil {
			a.gitError(w, err)
			return
		}
		ok := true
		if scope != "" {
			ok, scope, err = a.gitCredential(username, password, key)
			if err != nil {
				a.gitError(w, err)
				return
			}
		}
		if !ok || !canWrite(role) || scope == "read" || (policy != nil && policy.Archived) {
			http.Error(w, "Git write permission was revoked", http.StatusForbidden)
			return
		}
		hooks, err := a.store.protectedHookPath()
		if err != nil {
			a.gitError(w, err)
			return
		}
		ref := ""
		if policy != nil && policy.Protected {
			repo := repository{git: a.git, dir: a.store.repoPath(owner, name)}
			ref, err = repo.defaultRef(r.Context())
			if err != nil {
				a.gitError(w, err)
				return
			}
		}
		state, err := a.store.readState()
		if err != nil {
			a.gitError(w, err)
			return
		}
		protectedEnv = []string{"LOCALGIT_MAX_MIB=" + strconv.Itoa(state.Site.ObjectMiB), "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_1=core.hooksPath", "GIT_CONFIG_VALUE_1=" + hooks, "LOCALGIT_PROTECTED_REF=" + ref}
	}

	runContext := r.Context()
	if receive {
		// Once admitted, receive-pack must finish before the repository unlocks.
		runContext = context.Background()
	}
	ctx, cancel := context.WithCancel(runContext)
	defer cancel()
	command := exec.CommandContext(ctx, a.git.backend)
	if receive {
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		command.ExtraFiles = []*os.File{a.store.lock}
	}
	command.Env = append(append([]string{}, a.git.env...),
		"GIT_PROJECT_ROOT="+filepath.Join(a.store.root, "repos"),
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=transfer.hideRefs", "GIT_CONFIG_VALUE_0=refs/localgit",
		"GIT_HTTP_EXPORT_ALL=1",
		"PATH_INFO=/"+owner+"/"+name+".git/"+action,
		"QUERY_STRING="+query,
		"REQUEST_METHOD="+r.Method,
		"REMOTE_USER="+username,
		"CONTENT_TYPE="+r.Header.Get("Content-Type"),
		"CONTENT_LENGTH="+strconv.FormatInt(size, 10),
		"HTTP_CONTENT_ENCODING="+r.Header.Get("Content-Encoding"),
		"HTTP_GIT_PROTOCOL="+r.Header.Get("Git-Protocol"),
	)
	command.Env = append(command.Env, protectedEnv...)
	if file != nil {
		command.Stdin = file
	}
	command.Stderr = a.log.Writer()
	if r.Context().Err() != nil {
		return
	}
	output, err := command.StdoutPipe()
	if err != nil {
		a.gitError(w, err)
		return
	}
	if err = command.Start(); err != nil {
		a.gitError(w, err)
		return
	}
	if receive {
		defer a.audit(username, "Git 推送请求", key)
	}
	reader := bufio.NewReader(output)
	defer func() {
		if receive {
			if _, err := io.Copy(io.Discard, reader); err != nil {
				a.log.Printf("drain Git receive response: %v", err)
			}
		}
		if err := command.Wait(); err != nil {
			a.log.Printf("Git backend: %v", err)
		}
	}()
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	status := http.StatusOK
	if err == nil && header.Get("Status") != "" {
		value, _, _ := strings.Cut(header.Get("Status"), " ")
		status, err = strconv.Atoi(value)
		if err == nil && (status < 200 || status > 599) {
			err = fmt.Errorf("invalid Git backend response status %d", status)
		}
	}
	if err != nil {
		if !receive {
			cancel()
		}
		a.gitError(w, fmt.Errorf("parse Git response: %w", err))
		return
	}
	if r.Context().Err() != nil {
		return
	}
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Encoding"} {
		if value := header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(status)
	if _, err = io.Copy(w, reader); err != nil {
		if !receive {
			cancel()
		}
		a.log.Printf("write Git response: %v", err)
	}
}

func (a *app) gitError(w http.ResponseWriter, err error) {
	a.log.Printf("Git service: %v", err)
	http.Error(w, "Git service unavailable", http.StatusInternalServerError)
}
