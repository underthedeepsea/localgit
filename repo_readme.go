package main

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

type repoReadme struct {
	Name, URL, Notice string
	Document          markdownDocument
}

func isMarkdown(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".mdown", ".markdown", ".mkd":
		return true
	}
	return strings.EqualFold(path.Base(name), "README")
}

func (repo repository) readme(ctx context.Context, root string, req repoRequest, entries []treeEntry) (*repoReadme, error) {
	for _, name := range []string{"README.md", "README.markdown", "README.mdown", "README", "README.txt"} {
		for _, entry := range entries {
			if entry.Kind != "blob" || !strings.EqualFold(entry.Name, name) {
				continue
			}
			req.path = entry.Name
			result := &repoReadme{Name: displayGitName(entry.Name), URL: req.url(root) + "#source"}
			preview, err := repo.blob(ctx, entry.OID)
			if err != nil {
				return nil, err
			}
			result.Notice = preview.notice
			if result.Notice != "" {
				return result, nil
			}
			content := strings.Join(preview.lines, "\n")
			if strings.HasSuffix(strings.ToLower(entry.Name), ".txt") {
				result.Document.Blocks = []markdownNode{{Kind: "code", Value: content}}
			} else {
				result.Document = renderDocument(content, root, req, "readme")
			}
			return result, nil
		}
	}
	return nil, nil
}

// Local images use the same membership and commit checks as ordinary files.
// Only raster images are served. HTML, SVG and symlink targets are excluded.
func serveDocumentImage(w http.ResponseWriter, r *http.Request, repo repository, q url.Values) {
	if !acceptMethod(w, r, http.MethodGet) {
		return
	}
	reject := func() { http.NotFound(w, r) }
	q.Del("view")
	req, err := parseRepoRequest(q.Encode())
	if err != nil || req.path == "" || !validOID(req.revision) {
		reject()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if repo.verifyCommit(ctx, req.revision) != nil {
		reject()
		return
	}
	entry, err := repo.findEntry(ctx, req.revision, req.path)
	if err != nil || entry.Kind != "blob" {
		reject()
		return
	}
	raw, err := repo.read(ctx, 4<<20, "cat-file", "blob", entry.OID)
	if err != nil {
		reject()
		return
	}
	mime := http.DetectContentType(raw)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Write(raw)
	default:
		reject()
	}
}
