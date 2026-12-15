package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type versionTag struct {
	Name, Label, Commit, Link, Archive string
	Annotated                          bool
}

type releaseView struct {
	Document             markdownDocument
	ID, DateLabel, Short string
	releaseRecord
	Link, Archive string
}

type repoExtraPage struct {
	Draft                   releaseRecord
	Root, View, Code, Error string
	CanWrite                bool
	Refs                    []string
	Tags                    []versionTag
	Releases                []releaseView
	Base, Head              string
	BaseLink, HeadLink      string
	Diff                    *commitDetail
}

func extraURL(root, view string, values url.Values) string {
	if values == nil {
		values = make(url.Values)
	}
	values.Set("view", view)
	return root + "?" + values.Encode()
}

func (repo repository) tags(ctx context.Context) ([]versionTag, error) {
	data, err := repo.read(ctx, 1<<20, "for-each-ref", "--sort=refname",
		"--format=%(refname:strip=2)%00%(objecttype)%00%(objectname)%00%(*objecttype)%00%(*objectname)", "refs/tags")
	if err != nil {
		return nil, err
	}
	var tags []versionTag
	for _, row := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if row == "" {
			continue
		}
		fields := strings.Split(row, "\x00")
		if len(fields) != 5 {
			return nil, errors.New("invalid Git tag record")
		}
		tag := versionTag{Name: fields[0], Label: displayGitName(fields[0]), Annotated: fields[1] == "tag"}
		switch {
		case fields[1] == "commit" && validOID(fields[2]):
			tag.Commit = fields[2]
		case fields[3] == "commit" && validOID(fields[4]):
			tag.Commit = fields[4]
		case fields[3] == "tag":
			tag.Commit, err = repo.version(ctx, "tag:"+tag.Name)
			if err != nil && !errors.Is(err, errObjectMissing) {
				return nil, err
			}
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

func (repo repository) version(ctx context.Context, value string) (string, error) {
	if kind, name, found := strings.Cut(value, ":"); found {
		if name == "" || len(name) > 4096 || strings.ContainsRune(name, 0) {
			return "", errObjectMissing
		}
		if kind == "branch" {
			ref, err := repo.branch(ctx, name)
			if err != nil {
				return "", err
			}
			return ref.OID, repo.verifyCommit(ctx, ref.OID)
		}
		if kind != "tag" {
			return "", errObjectMissing
		}
		// Validate first and require an exact tag name before peeling it to a commit.
		if _, err := repo.read(ctx, 32, "check-ref-format", "refs/tags/"+name); exitStatus(err, 1) {
			return "", errObjectMissing
		} else if err != nil {
			return "", err
		}
		ref := "refs/tags/" + name
		if _, err := repo.read(ctx, 128, "show-ref", "--verify", "--hash", "--", ref); exitStatus(err, 128) {
			return "", errObjectMissing
		} else if err != nil {
			return "", err
		}
		result, err := repo.read(ctx, 128, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if exitStatus(err, 1) {
			return "", errObjectMissing
		}
		if err != nil {
			return "", err
		}
		oid := strings.TrimSpace(string(result))
		if !validOID(oid) {
			return "", errObjectMissing
		}
		return oid, nil
	}
	return value, repo.verifyCommit(ctx, value)
}

func (a *app) repoExtras(w http.ResponseWriter, r *http.Request, user, owner, name, role string, repo repository, params url.Values) {
	root := "/repos/" + owner + "/" + name
	page := &repoExtraPage{Root: root, View: params.Get("view"), Code: root, CanWrite: canWrite(role)}
	status := http.StatusOK
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	switch page.View {
	case "compare":
		if !acceptMethod(w, r, http.MethodGet) {
			return
		}
		err := repo.loadCompare(ctx, page, params)
		if errors.Is(err, errObjectMissing) {
			page.Error = "找不到指定的两个提交、分支或标签，请核对输入。"
			page.Diff = nil
			status = http.StatusBadRequest
		} else if err != nil {
			a.webError(w, err)
			return
		}
		if page.Diff != nil && (params.Get("base") != page.Base || params.Get("head") != page.Head) {
			link := url.Values{"base": {page.Base}, "head": {page.Head}}
			if value := params.Get("file"); value != "" {
				link.Set("file", value)
			}
			http.Redirect(w, r, extraURL(root, "compare", link), http.StatusSeeOther)
			return
		}
	case "release-preview":
		if !acceptMethod(w, r, http.MethodPost) {
			return
		}
		if !canWrite(role) {
			a.notFound(w, r, user)
			return
		}
		notes := strings.TrimSpace(r.PostForm.Get("notes"))
		if len(notes) > 8<<10 || !utf8.ValidString(notes) {
			http.Error(w, "发布说明最多为 8 KiB。", http.StatusBadRequest)
			return
		}
		req := repoRequest{}
		if tag := r.PostForm.Get("tag"); tag != "" {
			oid, err := repo.version(ctx, "tag:"+tag)
			if err != nil {
				http.Error(w, "标签已不可用，请刷新后重新选择。", http.StatusBadRequest)
				return
			}
			req.revision = oid
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Orbit-Preview", "markdown")
		doc := releaseDocument(strings.TrimSpace(r.PostForm.Get("title")), notes, root, req, "draft")
		if err := pages.ExecuteTemplate(w, "markdown-preview", doc); err != nil {
			a.log.Printf("render release preview: %v", err)
		}
		return
	case "tags":
		if r.Method == http.MethodPost {
			if !canWrite(role) {
				a.notFound(w, r, user)
				return
			}
			page.Draft = releaseRecord{Tag: r.PostForm.Get("tag"), Title: r.PostForm.Get("title"), Notes: r.PostForm.Get("notes")}
			if err := a.createRelease(ctx, repo, owner+"/"+name, user, r.PostForm); errors.Is(err, errObjectMissing) {
				page.Error = "请选择有效标签，标题限 120 字，说明限 8 KiB。"
			} else if errors.Is(err, errExists) {
				page.Error = "该标签已经发布。"
			} else if err != nil {
				a.webError(w, err)
				return
			} else {
				a.audit(user, "创建发布", owner+"/"+name)
				http.Redirect(w, r, extraURL(root, "tags", nil), http.StatusSeeOther)
				return
			}
		} else if !acceptMethod(w, r, http.MethodGet) {
			return
		}
		if err := a.loadTags(ctx, repo, owner+"/"+name, page); err != nil {
			a.webError(w, err)
			return
		}
	case "archive":
		if !acceptMethod(w, r, http.MethodGet) {
			return
		}
		oid := params.Get("rev")
		err := repo.verifyCommit(ctx, oid)
		if errors.Is(err, errObjectMissing) {
			a.notFound(w, r, user)
			return
		}
		if err != nil {
			a.webError(w, err)
			return
		}
		a.writeArchive(w, r.Context(), repo, name, oid)
		return
	default:
		a.notFound(w, r, user)
		return
	}
	a.render(w, r, pageData{View: "repo-extra", Title: name, User: user, Owner: owner, Repo: name, Extra: page, OwnerRole: role == "owner"}, status)
}

func (repo repository) loadCompare(ctx context.Context, page *repoExtraPage, params url.Values) error {
	page.Base, page.Head = params.Get("base"), params.Get("head")
	branches, _, _, err := repo.branches(ctx)
	if err != nil {
		return err
	}
	for _, branch := range branches {
		if utf8.ValidString(branch.Name) {
			page.Refs = append(page.Refs, "branch:"+branch.Name)
		}
	}
	tags, err := repo.tags(ctx)
	if err != nil {
		return err
	}
	for _, tag := range tags {
		if tag.Commit != "" && utf8.ValidString(tag.Name) {
			page.Refs = append(page.Refs, "tag:"+tag.Name)
		}
	}
	if page.Base == "" && page.Head == "" {
		return nil
	}
	base, err := repo.version(ctx, page.Base)
	if err != nil {
		return err
	}
	head, err := repo.version(ctx, page.Head)
	if err != nil {
		return err
	}
	page.Base, page.Head = base, head
	page.BaseLink = (repoRequest{revision: base}).url(page.Root)
	page.HeadLink = (repoRequest{revision: head}).url(page.Root)
	selected := 0
	if values := params.Get("file"); values != "" {
		selected, err = strconv.Atoi(values)
		if err != nil || selected < 1 || selected > diffFileLimit {
			return errObjectMissing
		}
	}
	page.Diff = &commitDetail{}
	return repo.browseChanges(ctx, page.Diff, base, head, selected, func(file int) string {
		values := url.Values{"base": {base}, "head": {head}}
		if file > 0 {
			values.Set("file", strconv.Itoa(file))
		}
		return extraURL(page.Root, "compare", values)
	})
}

func (a *app) loadTags(ctx context.Context, repo repository, key string, page *repoExtraPage) error {
	tags, err := repo.tags(ctx)
	if err != nil {
		return err
	}
	state, err := a.store.readState()
	if err != nil {
		return err
	}
	for _, tag := range tags {
		if tag.Commit != "" {
			tag.Link = (repoRequest{revision: tag.Commit}).url(page.Root)
			tag.Archive = extraURL(page.Root, "archive", url.Values{"rev": {tag.Commit}})
		}
		page.Tags = append(page.Tags, tag)
	}
	for _, record := range state.Releases[key] {
		req := repoRequest{revision: record.Commit}
		id := fmt.Sprintf("release-%x", sha256.Sum256([]byte(record.Tag)))[:24]
		view := releaseView{releaseRecord: record, ID: id, DateLabel: record.Date, Short: record.Commit, Link: req.url(page.Root),
			Archive: extraURL(page.Root, "archive", url.Values{"rev": {record.Commit}})}
		if len(view.Short) > 8 {
			view.Short = view.Short[:8]
		}
		if at, err := time.Parse(time.RFC3339Nano, record.Date); err == nil {
			view.DateLabel = at.Local().Format("2006-01-02 15:04 -07:00")
		}
		if record.Notes != "" {
			view.Document = releaseDocument(record.Title, record.Notes, page.Root, req, id)
		}
		page.Releases = append(page.Releases, view)
	}
	sort.Slice(page.Releases, func(i, j int) bool {
		return page.Releases[i].Date > page.Releases[j].Date ||
			(page.Releases[i].Date == page.Releases[j].Date && page.Releases[i].Tag < page.Releases[j].Tag)
	})
	return nil
}

func (a *app) createRelease(ctx context.Context, repo repository, key, user string, form url.Values) error {
	title, notes, tag := strings.TrimSpace(form.Get("title")), strings.TrimSpace(form.Get("notes")), form.Get("tag")
	if title == "" || utf8.RuneCountInString(title) > 120 || len(notes) > 8<<10 || !utf8.ValidString(title+notes+tag) {
		return errObjectMissing
	}
	lock := a.store.repoWriteLock(key)
	lock.Lock()
	defer lock.Unlock()
	oid, err := repo.version(ctx, "tag:"+tag)
	if err != nil {
		return err
	}
	return a.store.changeState(func(s *serviceState) error {
		owner, _, valid := keyParts(key)
		if !valid || (s.Repos[key] != nil && s.Repos[key].Archived) || !canWrite(roleFor(s.Repos[key], user, owner)) {
			return errObjectMissing
		}
		if s.Releases == nil {
			s.Releases = make(map[string]map[string]releaseRecord)
		}
		if s.Releases[key] == nil {
			s.Releases[key] = make(map[string]releaseRecord)
		}
		if _, exists := s.Releases[key][tag]; exists {
			return errExists
		}
		ref := fmt.Sprintf("refs/localgit/releases/%x", sha256.Sum256([]byte(tag)))
		if _, err := repo.read(ctx, 128, "update-ref", ref, oid); err != nil {
			return err
		}
		s.Releases[key][tag] = releaseRecord{Tag: tag, Commit: oid, Title: title, Notes: notes, Author: user, Date: time.Now().UTC().Format(time.RFC3339Nano)}
		return nil
	})
}

func (a *app) writeArchive(w http.ResponseWriter, ctx context.Context, repo repository, name, oid string) {
	cmd := repo.git.command(ctx, "--no-replace-objects", "--git-dir="+repo.dir, "archive", "--format=tar", "--prefix="+name+"/", oid)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		a.webError(w, err)
		return
	}
	if err = cmd.Start(); err != nil {
		a.webError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+"-"+oid[:8]+`.tar.gz"`)
	archive := gzip.NewWriter(w)
	if _, err = io.Copy(archive, pipe); err != nil {
		cmd.Process.Kill()
	}
	if err = archive.Close(); err != nil {
		a.log.Printf("close Git archive response: %v", err)
	}
	if err = cmd.Wait(); err != nil {
		a.log.Printf("git archive: %v", err)
	}
}
