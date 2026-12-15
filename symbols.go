package main

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Physical locations in one Git snapshot. The index never runs a build,
// resolves a network dependency or opens files in the working tree.
type sourceBlock struct {
	Name       string
	Start, End int
}

type symbolIndex struct {
	Blocks    []sourceBlock
	Targets   map[string]symbolTarget
	Functions []callFunction
	Partial   bool
}

type symbolTarget struct {
	sourceBlock
	File, URL string
	Candidate bool
}

type callFunction struct {
	sourceBlock
	File, URL string
	Preview   []string
	Calls     []callSite
}

type callSite struct {
	To, Line, Column int
	Candidate        bool
}

type goSource struct {
	name      string
	lines     []string
	file      *ast.File
	positions *gotoken.FileSet
	imports   map[string]string
}

func parseGoSource(name, content string) *goSource {
	positions := gotoken.NewFileSet()
	file, err := parser.ParseFile(positions, "", content, 0)
	if err != nil {
		return nil
	}
	src := &goSource{name, strings.Split(strings.TrimSuffix(content, "\n"), "\n"), file, positions, map[string]string{}}
	for _, spec := range file.Imports {
		name, err := strconv.Unquote(spec.Path.Value)
		if err != nil || name == "" || strings.HasPrefix(name, "/") || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") {
			continue
		}
		alias := path.Base(name)
		if spec.Name != nil {
			alias = spec.Name.Name
		}
		src.imports[alias] = name
	}
	return src
}

func (s *goSource) block(name string, n ast.Node) sourceBlock {
	return sourceBlock{name, s.positions.PositionFor(n.Pos(), false).Line, s.positions.PositionFor(n.End(), false).Line}
}

// Scan small snapshots as a unit so that a leaf can also show its callers.
// Never select an arbitrary subset of an over-budget package.
func (repo repository) goSymbols(ctx context.Context, req repoRequest, root, content string) *symbolIndex {
	current := parseGoSource(req.path, content)
	if current == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	neighbors, module, complete := repo.goNeighbors(ctx, req, current)
	return buildSymbols(append([]*goSource{current}, neighbors...), root, req.revision, module, !complete)
}

func (repo repository) goNeighbors(ctx context.Context, req repoRequest, current *goSource) ([]*goSource, string, bool) {
	raw, err := repo.read(ctx, 256<<10, "ls-tree", "-rz", "--full-tree", req.revision)
	if err != nil {
		return nil, "", false
	}
	entries, err := parseTree(raw)
	if err != nil {
		return nil, "", false
	}
	module := ""
	var files []treeEntry
	for _, entry := range entries {
		if entry.Kind != "blob" || entry.Name == req.path {
			continue
		}
		if entry.Name == "go.mod" {
			data, err := repo.read(ctx, 64<<10, "cat-file", "blob", entry.OID)
			if err != nil {
				return nil, "", false
			}
			for _, line := range strings.Split(string(data), "\n") {
				if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
					module = strings.Trim(f[1], "\"")
					break
				}
			}
			if module == "" {
				return nil, "", false
			}
		}
		if strings.HasSuffix(entry.Name, ".go") && !strings.HasSuffix(entry.Name, "_test.go") && !strings.Contains("/"+entry.Name, "/vendor/") {
			files = append(files, entry)
		}
	}
	const limit = 16
	complete := len(files) <= limit
	if !complete {
		dirs := map[string]bool{path.Dir(req.path): true}
		for _, name := range current.imports {
			if dir, _ := localImport(module, name); dir != "" {
				dirs[dir] = true
			}
		}
		var related []treeEntry
		for _, entry := range files {
			if dirs[path.Dir(entry.Name)] {
				related = append(related, entry)
			}
		}
		files = related
		if len(files) > limit {
			return nil, "", false
		}
	}
	var sources []*goSource
	budget := 2 << 20
	for _, e := range files {
		if !utf8.ValidString(e.Name) || len(e.Name) > 4096 {
			return nil, "", false
		}
		data, err := repo.read(ctx, fileLimit, "cat-file", "blob", e.OID)
		budget -= len(data)
		if err != nil || budget < 0 || bytes.Count(data, []byte{'\n'}) >= lineLimit {
			return nil, "", false
		}
		other := parseGoSource(e.Name, strings.ReplaceAll(string(data), "\r\n", "\n"))
		if other == nil {
			return nil, "", false
		}
		sources = append(sources, other)
	}
	return sources, module, complete
}

func localImport(module, name string) (string, bool) {
	if module != "" {
		if name == module {
			return ".", false
		}
		if strings.HasPrefix(name, module+"/") {
			return strings.TrimPrefix(name, module+"/"), false
		}
	} else if strings.Contains(name, "/") {
		// Legacy GOPATH projects can provide only a directory-name hint.
		return path.Base(name), true
	}
	return "", false
}

type goDefinition struct {
	source *goSource
	fn     *ast.FuncDecl
}

func buildSymbols(sources []*goSource, root, rev, module string, partial bool) *symbolIndex {
	index := &symbolIndex{Targets: map[string]symbolTarget{}, Partial: partial}
	type functionKey struct{ dir, name string }
	lookup := map[functionKey]int{}
	var defs []goDefinition
	budget := 128 << 10
	for _, src := range sources {
		for _, decl := range src.file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				block := src.block(d.Name.Name, d)
				if src == sources[0] {
					index.Blocks = append(index.Blocks, block)
				}
				if d.Body == nil || d.Name.Name == "_" {
					continue
				}
				id := len(defs)
				if d.Recv == nil {
					key := functionKey{path.Dir(src.name), block.Name}
					if _, exists := lookup[key]; exists || id >= 128 {
						lookup[key] = -1
					} else {
						lookup[key] = id
					}
				}
				if id >= 128 {
					index.Partial = true
					continue
				}
				dest := repoRequest{revision: rev, path: src.name}
				f := callFunction{sourceBlock: block, File: src.name, URL: dest.url(root) + "#L" + strconv.Itoa(block.Start)}
				for i := block.Start - 1; i < block.End && len(f.Preview) < 12; i++ {
					line := src.lines[i]
					if len(line) > 1024 || len(line) > budget {
						break
					}
					f.Preview = append(f.Preview, line)
					budget -= len(line)
				}
				defs = append(defs, goDefinition{src, d})
				index.Functions = append(index.Functions, f)
			case *ast.GenDecl:
				if src != sources[0] {
					continue
				}
				for _, spec := range d.Specs {
					if typ, ok := spec.(*ast.TypeSpec); ok {
						index.Blocks = append(index.Blocks, src.block(typ.Name.Name, typ))
					}
				}
			}
		}
	}
	left := 512
	for i, d := range defs {
		src := d.source
		ast.Inspect(d.fn.Body, func(n ast.Node) bool {
			if left == 0 {
				index.Partial = true
				return false
			}
			if _, closure := n.(*ast.FuncLit); closure {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var name *ast.Ident
			dir, prefix, candidate := path.Dir(src.name), "", false
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				if fn.Obj != nil && fn.Obj.Kind != ast.Fun {
					return true
				}
				name = fn
			case *ast.SelectorExpr:
				pkg, ok := fn.X.(*ast.Ident)
				if !ok || pkg.Obj != nil || !fn.Sel.IsExported() {
					return true
				}
				dir, candidate = localImport(module, src.imports[pkg.Name])
				if dir == "" {
					return true
				}
				prefix, name = pkg.Name+".", fn.Sel
			default:
				return true
			}
			to, ok := lookup[functionKey{dir, name.Name}]
			if !ok || to < 0 {
				return true
			}
			if prefix == "" && defs[to].source.file.Name.Name != src.file.Name.Name {
				return true
			}
			pos := src.positions.PositionFor(name.Pos(), false)
			f := &index.Functions[i]
			f.Calls = append(f.Calls, callSite{to, pos.Line, pos.Column, candidate})
			left--
			if src == sources[0] && defs[to].source != src {
				target := index.Functions[to]
				index.Targets[prefix+name.Name] = symbolTarget{target.sourceBlock, target.File, target.URL, candidate}
			}
			return true
		})
	}
	return index
}
