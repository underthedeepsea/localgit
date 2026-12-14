package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A tour uses a fixed commit for every scene. Only the final branch check
// reads a live ref. The regular repository ACL is checked before this view.
type tourChange struct{ Name, Label string }

type repoTour struct {
	Head                      repoCommit
	Before, After             commitSummary
	Old, New                  filmFrame
	Source, Evolution, Replay string
	Patch                     *changedFile
	Changes                   []tourChange
	ChangeCount               int
	Next                      []repoLink
}

func (a *app) tourPage(w http.ResponseWriter, r *http.Request, user, owner, name, root string, repo repository, params url.Values) {
	if !acceptMethod(w, r, http.MethodGet) {
		return
	}
	params.Del("view")
	req, err := parseRepoRequest(params.Encode())
	if err != nil || req.page != 1 || req.path != "" {
		a.notFound(w, r, user)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// Browse the directory and history using the same resolved snapshot.
	b, err := repo.browse(ctx, root, req)
	if err == nil && b == nil {
		http.Redirect(w, r, root, http.StatusSeeOther)
		return
	}
	if errors.Is(err, errObjectMissing) {
		a.notFound(w, r, user)
		return
	}
	if err != nil {
		a.webError(w, err)
		return
	}
	if b.Latest == nil {
		http.Redirect(w, r, b.Code, http.StatusSeeOther)
		return
	}
	t := repoTour{Head: *b.Latest}
	if user == owner {
		names, _ := a.store.listRepos(owner)
		for _, other := range names {
			if other != name {
				t.Next = append(t.Next, repoLink{Name: other, URL: "/repos/" + owner + "/" + other + "?view=tour", Selected: params.Get("next") == other})
			}
		}
	}
	repo.tourScenes(ctx, b, &t)
	a.render(w, r, pageData{View: "tour", Title: name + " · 仓库巡览", Repo: name, Owner: owner, User: user, Browser: b, Tour: &t}, http.StatusOK)
}

func (repo repository) tourScenes(ctx context.Context, b *repoBrowser, t *repoTour) {
	repo.populateGraph(ctx, b)
	parent, _, _ := strings.Cut(t.Head.ParentOIDs, " ")
	changes, err := repo.commitChanges(ctx, parent, b.OID)
	if err == nil {
		t.ChangeCount = len(changes)
		for _, change := range changes {
			if len(t.Changes) >= 6 {
				break
			}
			path := change.NewPath
			if path == "" {
				path = change.OldPath
			}
			label, _ := changeLabel(change.Status)
			t.Changes = append(t.Changes, tourChange{Name: displayGitName(path), Label: label})
		}
	}
	path := b.Visual.StartPath
	if path == "" {
		return
	}
	versions, err := repo.commitLog(ctx, 0, 2, []string{"--first-parent", b.OID}, ":(literal)"+path)
	if err != nil || len(versions) == 0 {
		return
	}
	t.After = versions[0]
	if len(versions) > 1 {
		t.Before = versions[1]
		t.Old, _ = repo.frame(ctx, path, t.Before.OID, "")
	}
	t.New, err = repo.frame(ctx, path, t.After.OID, t.Before.OID)
	if err != nil || len(t.New.Lines) == 0 {
		return
	}
	t.Source = (repoRequest{branch: b.BranchName, path: path, revision: b.OID}).url(b.Root)
	t.Evolution = t.Source + "#journey"
	// A file may have been untouched by the repository's last commit.
	// Use its own most recent change and compare against its first parent.
	parents, err := repo.commitParents(ctx, t.After.OID)
	if err != nil {
		return
	}
	base := ""
	if len(parents) > 0 {
		base = parents[0]
	}
	patch, err := repo.filePatch(ctx, base, t.After.OID, commitChange{NewPath: path})
	if err != nil || len(patch.Hunks) == 0 {
		return
	}
	patch.Copy = ""
	t.Patch = &changedFile{Index: 1, Name: displayGitName(path), Patch: patch}
	t.Replay = (repoRequest{commit: true, branch: b.BranchName, revision: t.After.OID}).url(b.Root)
}
