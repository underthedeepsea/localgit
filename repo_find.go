package main

import (
	"context"
	"errors"
	"strings"
)

const (
	findTreeLimit   = 8 << 20
	findResultLimit = 100
	findQueryLimit  = 180
)

type repoSearch struct {
	Query   string
	Results []repoEntry
	More    bool
	Notice  string
}

func (repo repository) findFiles(ctx context.Context, root string, req repoRequest) (*repoSearch, error) {
	search := &repoSearch{Query: req.query}
	if req.query == "" {
		return search, nil
	}
	data, err := repo.read(ctx, findTreeLimit, "ls-tree", "-r", "-z", "--full-tree", req.revision)
	if errors.Is(err, errObjectLimit) {
		search.Notice = "此提交的文件树超过查找上限。可通过目录逐级浏览。"
		return search, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := parseTree(data)
	if err != nil {
		return nil, err
	}
	query := strings.ToLower(req.query)
	for _, entry := range entries {
		if !strings.Contains(strings.ToLower(entry.Name), query) {
			continue
		}
		if len(search.Results) == findResultLimit {
			search.More = true
			break
		}
		link := repoRequest{branch: req.branch, revision: req.revision, path: entry.Name}
		search.Results = append(search.Results, repoEntry{
			Name: displayGitName(entry.Name), URL: link.url(root), Kind: entry.Kind, Label: entryLabel(entry.Kind),
		})
	}
	return search, nil
}
