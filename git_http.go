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

	username, password, ok := r.BasicAuth()
	if ok {
		var err error
		ok, err = a.authenticate(username, password)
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
	if username != owner {
		http.NotFound(w, r)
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

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	command := exec.CommandContext(ctx, a.git.backend)
	command.Env = append(append([]string{}, a.git.env...),
		"GIT_PROJECT_ROOT="+filepath.Join(a.store.root, "repos"),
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
	if file != nil {
		command.Stdin = file
	}
	command.Stderr = a.log.Writer()
	output, err := command.StdoutPipe()
	if err != nil {
		a.gitError(w, err)
		return
	}
	if err = command.Start(); err != nil {
		a.gitError(w, err)
		return
	}
	reader := bufio.NewReader(output)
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
		cancel()
		command.Wait()
		a.gitError(w, fmt.Errorf("parse Git response: %w", err))
		return
	}
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Encoding"} {
		if value := header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(status)
	if _, err = io.Copy(w, reader); err != nil {
		cancel()
		a.log.Printf("write Git response: %v", err)
	}
	if err := command.Wait(); err != nil {
		a.log.Printf("Git backend: %v", err)
	}
}

func (a *app) gitError(w http.ResponseWriter, err error) {
	a.log.Printf("Git service: %v", err)
	http.Error(w, "Git service unavailable", http.StatusInternalServerError)
}
