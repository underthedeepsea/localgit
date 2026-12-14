package main

import (
	"bytes"
	"context"
	"sort"
	"strings"
	"time"
)

type fileNode struct {
	Name, URL string
	Current   bool
	Expanded  bool
	Children  []*fileNode
}

// The sidebar is optional. Bound the work on large trees and leave directory
// browsing and the pinned file finder available when it would be too large.
func (repo repository) fileExplorer(ctx context.Context, root string, target repoRequest) []*fileNode {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	data, err := repo.read(ctx, 128<<10, "ls-tree", "-rz", "--name-only", "--full-tree", target.revision)
	if err != nil || bytes.Count(data, []byte{0}) > 800 {
		return nil
	}
	tree := &fileNode{}
	dirs := map[string]*fileNode{"": tree}
	files := bytes.Split(bytes.TrimSuffix(data, []byte{0}), []byte{0})
	for _, file := range files {
		path := string(file)
		if path == "" || strings.Count(path, "/") > 24 {
			return nil
		}
		parent := tree
		prefix := ""
		name := path
		for {
			part, rest, dir := strings.Cut(name, "/")
			if !dir {
				break
			}
			prefix += part + "/"
			if dirs[prefix] == nil {
				if len(dirs) > 800 {
					return nil
				}
				child := &fileNode{
					Name:     displayGitName(part),
					Expanded: len(files) <= 10 || strings.HasPrefix(target.path, prefix),
				}
				parent.Children = append(parent.Children, child)
				dirs[prefix] = child
			}
			parent = dirs[prefix]
			name = rest
		}
		link := repoRequest{branch: target.branch, revision: target.revision, path: path}
		parent.Children = append(parent.Children, &fileNode{
			Name: displayGitName(name), URL: link.url(root), Current: path == target.path,
		})
	}
	for _, d := range dirs {
		// ls-tree returns files in Git path order. Keep that ordering in each group.
		sort.SliceStable(d.Children, func(i, j int) bool {
			return len(d.Children[i].Children) > 0 && len(d.Children[j].Children) == 0
		})
	}
	return tree.Children
}
