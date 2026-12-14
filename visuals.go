package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type visualProfile struct {
	Language, StartPath                  string
	Files, Branches, Activity, Hue, Seed int
}

type palette struct {
	name string
	hue  int
}

var filePalettes = map[string]palette{
	".go": {"Go", 0}, ".js": {"JavaScript", 162}, ".jsx": {"JavaScript", 162}, ".ts": {"TypeScript", -32}, ".tsx": {"TypeScript", -32},
	".py": {"Python", 46}, ".rs": {"Rust", 139}, ".sh": {"Shell", 91}, ".java": {"Java", 103}, ".rb": {"Ruby", 112},
	".c": {"C", -65}, ".h": {"C", -65}, ".cpp": {"C++", 22}, ".swift": {"Swift", 127}, ".css": {"CSS", 29}, ".html": {"HTML", 85},
	".php": {"PHP", 39}, ".kt": {"Kotlin", 81}, ".vue": {"Vue", -79}, ".sql": {"SQL", 20},
}

// Visual metadata is optional. A large tree must not prevent normal browsing.
func (repo repository) profile(ctx context.Context, root, oid string, branches int) visualProfile {
	hash := fnv.New32a()
	hash.Write([]byte(root))
	p := visualProfile{Branches: branches, Seed: int(hash.Sum32() % 360)}
	data, err := repo.read(ctx, treeLimit, "ls-tree", "-r", "--name-only", "-z", oid)
	if err != nil {
		return p
	}
	counts := map[string]int{}
	score := 0
	for _, raw := range bytes.Split(data, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		p.Files++
		name := string(raw)
		ext := strings.ToLower(path.Ext(name))
		lang, ok := filePalettes[ext]
		rank := 0
		if ok {
			counts[lang.name]++
			if counts[lang.name] > counts[p.Language] {
				p.Language = lang.name
				p.Hue = lang.hue
			}
			rank = 2
			if !strings.Contains(name, "/") {
				rank = 4
			}
			if path.Base(name) == "main"+ext {
				rank++
			}
		} else if strings.EqualFold(name, "readme.md") {
			rank = 3
		} else if ext == ".md" || ext == ".txt" || ext == ".json" {
			rank = 1
		}
		if rank > score && utf8.ValidString(name) && len(name) <= 4096 {
			score = rank
			p.StartPath = name
		}
	}
	if p.Language == "" {
		p.Language = "文本"
		p.Hue = p.Seed
	}
	recent, err := repo.read(ctx, 4096, "log", "--format=%ct", "-n", "32", oid, "--")
	if err == nil {
		var latest int64
		for i, s := range strings.Fields(string(recent)) {
			when, _ := strconv.ParseInt(s, 10, 64)
			if i == 0 {
				latest = when
			}
			if when >= latest-7*86400 && when <= latest {
				p.Activity++
			}
		}
	}
	return p
}

func refDigest(branches []branchRef) string {
	h := sha256.New()
	for _, b := range branches {
		h.Write([]byte(b.Name + "\x00" + b.OID + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

type tipState struct {
	OID, Refs string
	Changed   []string
}

func (repo repository) tip(ctx context.Context, branch, before string) (tipState, error) {
	branches, selected, _, err := repo.branches(ctx)
	if err != nil {
		return tipState{}, err
	}
	if branch != "" {
		selected, err = repo.branch(ctx, branch)
		if err != nil {
			return tipState{}, err
		}
	}
	tip := tipState{OID: selected.OID, Refs: refDigest(branches)}
	if before == "" || before == tip.OID || tip.OID == "" {
		return tip, nil
	}
	if !validOID(before) {
		return tip, errObjectMissing
	}
	if repo.verifyCommit(ctx, before) != nil {
		return tip, nil
	}
	data, err := repo.read(ctx, treeLimit, diffArguments(before, tip.OID, []string{"--no-renames", "--name-only", "-z"})...)
	if err != nil {
		return tip, nil
	}
	for _, name := range bytes.Split(data, []byte{0}) {
		if len(name) > 0 && len(tip.Changed) < 1000 {
			tip.Changed = append(tip.Changed, string(name))
		}
	}
	return tip, nil
}

type filmFrame struct {
	Unavailable    bool
	Lines          []string
	Notice         string
	Added, Removed []int
}

func (repo repository) frame(ctx context.Context, name, oid, from string) (filmFrame, error) {
	var frame filmFrame
	lookup := func(rev string) (string, error) {
		if rev == "" {
			return "", nil
		}
		entry, err := repo.findEntry(ctx, rev, name)
		if errors.Is(err, errObjectMissing) || entry.Kind == "tree" || entry.Kind == "commit" {
			return "", nil
		}
		return entry.OID, err
	}
	next, err := lookup(oid)
	if err != nil {
		return frame, err
	}
	if next == "" {
		frame.Notice = "此版本中没有该文件。"
	} else {
		file, err := repo.blob(ctx, next)
		if err != nil {
			return frame, err
		}
		frame.Lines, frame.Notice = file.lines, file.notice
	}
	if from == "" || from == oid {
		return frame, nil
	}
	if err := repo.verifyCommit(ctx, from); err != nil {
		return frame, err
	}
	old, err := lookup(from)
	if err != nil || old == next {
		return frame, err
	}
	if next != "" && frame.Lines == nil {
		frame.Unavailable = true
		return frame, nil
	}
	if old == "" {
		for i := range frame.Lines {
			frame.Added = append(frame.Added, i+1)
		}
		return frame, nil
	}
	previous, err := repo.blob(ctx, old)
	if err != nil {
		return frame, err
	}
	if previous.lines == nil {
		frame.Unavailable = true
		return frame, nil
	}
	if next == "" {
		for i := range previous.lines {
			frame.Removed = append(frame.Removed, i+1)
		}
		return frame, nil
	}
	// Compare the verified blobs directly, without pathspec expansion, renames,
	// external helpers or repository-configured text conversion.
	data, err := repo.read(ctx, 2<<20, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "-U0", old, next, "--")
	if errors.Is(err, errObjectLimit) {
		frame.Unavailable = true
		return frame, nil
	}
	if err != nil {
		return frame, err
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if !bytes.HasPrefix(line, []byte("@@ ")) {
			continue
		}
		a, n, b, m, err := parseHunkHeader(string(line))
		if err != nil || n > lineLimit || m > lineLimit || len(frame.Removed)+n > lineLimit || len(frame.Added)+m > lineLimit {
			return filmFrame{Lines: frame.Lines, Notice: frame.Notice, Unavailable: true}, nil
		}
		for i := 0; i < n; i++ {
			frame.Removed = append(frame.Removed, a+i)
		}
		for i := 0; i < m; i++ {
			frame.Added = append(frame.Added, b+i)
		}
	}
	return frame, nil
}

// Called only after the normal session, membership and repository checks.
func (a *app) visualData(w http.ResponseWriter, r *http.Request, user string, repo repository, q url.Values) {
	if !acceptMethod(w, r, http.MethodGet) {
		return
	}
	if q.Get("user") != user {
		a.notFound(w, r, user)
		return
	}
	ok, err := a.store.versionMatches(q.Get("version"))
	if err != nil || !ok {
		http.Error(w, "页面已过期", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	var result any
	if q.Get("view") == "tip" {
		result, err = repo.tip(ctx, q.Get("branch"), q.Get("from"))
	} else {
		fields := url.Values{"path": {q.Get("path")}, "rev": {q.Get("rev")}}
		req, e := parseRepoRequest(fields.Encode())
		if e != nil || req.path == "" || !utf8.ValidString(req.path) {
			err = errObjectMissing
		} else if err = repo.verifyCommit(ctx, req.revision); err == nil {
			if q.Get("view") == "journey" {
				result, err = repo.commitLog(ctx, 0, 41, []string{"--first-parent", req.revision}, ":(literal)"+req.path)
			} else {
				result, err = repo.frame(ctx, req.path, req.revision, q.Get("from"))
			}
		}
	}
	if errors.Is(err, errObjectMissing) {
		a.notFound(w, r, user)
		return
	}
	if err != nil {
		http.Error(w, "无法读取快照", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(result)
}
