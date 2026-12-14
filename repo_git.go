package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	branchLimit = 200
	treeLimit   = 4 << 20
	fileLimit   = 256 << 10
	lineLimit   = 6000
	logPageSize = 20
	dirPageSize = 60
)

var (
	errObjectMissing = errors.New("Git object not found")
	errObjectLimit   = errors.New("Git output exceeds preview limit")
)

type repository struct {
	git gitTools
	dir string
}

type branchRef struct {
	Name string
	OID  string
}

type treeEntry struct {
	Name string
	OID  string
	Kind string
}

type commitSummary struct {
	ParentOIDs string
	OID        string
	Short      string
	Author     string
	Date       string
	Datetime   string
	Subject    string
}

func (repo repository) read(ctx context.Context, limit int64, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	flags := []string{"--no-pager", "--no-replace-objects", "--git-dir=" + repo.dir}
	cmd := repo.git.command(ctx, append(flags, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	output, err := io.ReadAll(io.LimitReader(pipe, limit+1))
	if err != nil || int64(len(output)) > limit {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil {
		return nil, err
	}
	if int64(len(output)) > limit {
		return nil, errObjectLimit
	}
	if waitErr != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], waitErr, strings.TrimSpace(stderr.String()))
	}
	return output, nil
}

func validOID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func exitStatus(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

func (repo repository) branches(ctx context.Context) ([]branchRef, branchRef, bool, error) {
	output, err := repo.read(ctx, 1<<20, "for-each-ref", "--count="+strconv.Itoa(branchLimit+1),
		"--sort=refname", "--format=%(refname:strip=2)%00%(objectname)", "refs/heads")
	if err != nil {
		return nil, branchRef{}, false, err
	}
	var branches []branchRef
	for _, row := range bytes.Split(bytes.TrimSuffix(output, []byte{'\n'}), []byte{'\n'}) {
		if len(row) == 0 {
			continue
		}
		name, oid, ok := strings.Cut(string(row), "\x00")
		if !ok || name == "" || !validOID(oid) {
			return nil, branchRef{}, false, errors.New("invalid Git branch list")
		}
		branches = append(branches, branchRef{Name: name, OID: oid})
	}
	more := len(branches) > branchLimit
	if more {
		branches = branches[:branchLimit]
	}
	if len(branches) == 0 {
		return nil, branchRef{}, false, nil
	}
	current := branches[0]
	head, err := repo.read(ctx, 8<<10, "symbolic-ref", "--quiet", "HEAD")
	switch {
	case err == nil:
		ref := strings.TrimSuffix(string(head), "\n")
		if strings.HasPrefix(ref, "refs/heads/") {
			name := strings.TrimPrefix(ref, "refs/heads/")
			for _, branch := range branches {
				if branch.Name == name {
					return branches, branch, more, nil
				}
			}
			if more {
				if branch, err := repo.branch(ctx, name); err == nil {
					return append([]branchRef{branch}, branches...), branch, more, nil
				} else if !errors.Is(err, errObjectMissing) {
					return nil, branchRef{}, false, err
				}
			}
		}
	case !exitStatus(err, 1):
		return nil, branchRef{}, false, err
	}
	return branches, current, more, nil
}

func (repo repository) branch(ctx context.Context, name string) (branchRef, error) {
	if name == "" || len(name) > 4096 {
		return branchRef{}, errObjectMissing
	}
	output, err := repo.read(ctx, 256, "show-ref", "--hash", "--verify", "--", "refs/heads/"+name)
	if exitStatus(err, 128) {
		return branchRef{}, errObjectMissing
	}
	if err != nil {
		return branchRef{}, err
	}
	oid := strings.TrimSpace(string(output))
	if !validOID(oid) {
		return branchRef{}, errors.New("invalid Git branch hash")
	}
	return branchRef{Name: name, OID: oid}, nil
}

func (repo repository) verifyCommit(ctx context.Context, oid string) error {
	if !validOID(oid) {
		return errObjectMissing
	}
	resolved, err := repo.read(ctx, 128, "rev-parse", "--verify", "--quiet", oid+"^{commit}")
	if exitStatus(err, 1) || (err == nil && string(resolved) != oid+"\n") {
		return errObjectMissing
	}
	return err
}

func (repo repository) findEntry(ctx context.Context, oid, path string) (treeEntry, error) {
	data, err := repo.read(ctx, 16<<10, "ls-tree", "-z", "--full-tree", oid, "--", ":(literal)"+path)
	if err != nil {
		return treeEntry{}, err
	}
	entries, err := parseTree(data)
	if err != nil {
		return treeEntry{}, err
	}
	if len(entries) != 1 || entries[0].Name != path {
		return treeEntry{}, errObjectMissing
	}
	return entries[0], nil
}

func (repo repository) directory(ctx context.Context, tree string) ([]treeEntry, error) {
	data, err := repo.read(ctx, treeLimit, "ls-tree", "-z", tree)
	if err != nil {
		return nil, err
	}
	entries, err := parseTree(data)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(entries, func(i, j int) bool {
		folderA, folderB := entries[i].Kind == "tree", entries[j].Kind == "tree"
		if folderA != folderB {
			return folderA
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func parseTree(data []byte) ([]treeEntry, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if data[len(data)-1] != 0 {
		return nil, errors.New("incomplete Git tree record")
	}
	rows := bytes.Split(data[:len(data)-1], []byte{0})
	entries := make([]treeEntry, 0, len(rows))
	for _, row := range rows {
		metadata, name, ok := strings.Cut(string(row), "\t")
		fields := strings.Fields(metadata)
		if !ok || name == "" || len(fields) != 3 || !validOID(fields[2]) {
			return nil, errors.New("invalid Git tree record")
		}
		kind := fields[1]
		if fields[0] == "120000" && kind == "blob" {
			kind = "symlink"
		}
		entries = append(entries, treeEntry{Name: name, Kind: kind, OID: fields[2]})
	}
	return entries, nil
}

func (repo repository) history(ctx context.Context, oid string, offset, count int) ([]commitSummary, error) {
	return repo.commitLog(ctx, offset, count, []string{oid})
}

func (repo repository) commitLog(ctx context.Context, offset, count int, revs []string, paths ...string) ([]commitSummary, error) {
	args := []string{"log", "--no-show-signature", "--no-notes",
		"--encoding=UTF-8", "-z", "--format=%H%x00%<(160,trunc)%an%x00%aI%x00%<(300,trunc)%s%x00%P",
		"--skip=" + strconv.Itoa(offset), "-n", strconv.Itoa(count)}
	args = append(args, revs...)
	args = append(args, "--")
	output, err := repo.read(ctx, 1<<20, append(args, paths...)...)
	if err != nil || len(output) == 0 {
		return nil, err
	}
	fields := bytes.Split(output[:len(output)-1], []byte{0})
	if output[len(output)-1] != 0 || len(fields)%5 != 0 {
		return nil, errors.New("invalid Git commit record")
	}
	commits := make([]commitSummary, 0, len(fields)/5)
	for i := 0; i < len(fields); i += 5 {
		hash, datetime := string(fields[i]), string(fields[i+2])
		author := strings.TrimRight(string(fields[i+1]), " ")
		subject := strings.TrimRight(string(fields[i+3]), " ")
		if !validOID(hash) {
			return nil, errors.New("invalid Git commit hash")
		}
		parents := string(fields[i+4])
		for _, parent := range strings.Fields(parents) {
			if !validOID(parent) {
				return nil, errors.New("invalid Git parent hash")
			}
		}
		date := "时间未知"
		if parsed, err := time.Parse(time.RFC3339, datetime); err == nil {
			date = parsed.Format("2006-01-02 15:04 -07:00")
		}
		if subject == "" {
			subject = "无提交主题"
		}
		if author == "" {
			author = "未知作者"
		}
		commits = append(commits, commitSummary{
			OID: hash, Short: hash[:8], Author: displayGitName(author), Subject: displayGitName(subject),
			Date: date, Datetime: datetime, ParentOIDs: parents,
		})
	}
	return commits, nil
}

type blobPreview struct {
	lines  []string
	notice string
	copy   string
}

func (repo repository) blob(ctx context.Context, oid string) (blobPreview, error) {
	sizeOut, err := repo.read(ctx, 64, "cat-file", "-s", oid)
	if err != nil {
		return blobPreview{}, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
	if err != nil || size < 0 {
		return blobPreview{}, errors.New("invalid Git file size")
	}
	if size > fileLimit {
		return blobPreview{notice: "文件超过 256 KiB，无法在网页中预览。"}, nil
	}
	output, err := repo.read(ctx, fileLimit, "cat-file", "blob", oid)
	if err != nil {
		return blobPreview{}, err
	}
	if !utf8.Valid(output) || bytes.IndexFunc(output, func(c rune) bool {
		return unicode.IsControl(c) && c != '\t' && c != '\n' && c != '\r'
	}) >= 0 {
		return blobPreview{notice: "文件是二进制或采用了非 UTF-8 编码，无法在网页中预览。"}, nil
	}
	if len(output) == 0 {
		return blobPreview{lines: []string{}, notice: "此文件为空。"}, nil
	}
	lineCount := bytes.Count(output, []byte{'\n'})
	if output[len(output)-1] != '\n' {
		lineCount++
	}
	if lineCount > lineLimit {
		return blobPreview{notice: "文件超过 6000 行，无法在网页中预览。"}, nil
	}
	text := strings.TrimSuffix(string(output), "\n")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return blobPreview{lines: lines, copy: base64.StdEncoding.EncodeToString(output)}, nil
}

func displayGitName(name string) string {
	if !utf8.ValidString(name) || strings.IndexFunc(name, func(c rune) bool {
		return !unicode.IsGraphic(c)
	}) >= 0 {
		return strconv.QuoteToGraphic(name)
	}
	return name
}
