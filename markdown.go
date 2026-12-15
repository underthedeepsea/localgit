package main

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Only known elements enter the view model. File content, including raw HTML,
// stays plain data and is escaped by html/template in its output context.
type markdownDocument struct {
	Blocks   []markdownNode
	Headings []markdownHeading
	Snippets []markdownHeading
	TitleID  string
}
type markdownHeading struct {
	ID, Label string
	Level     int
}
type markdownNode struct {
	Kind, Value, ID, URL, Label string
	Level                       int
	Checked, Break              bool
	Children                    []markdownNode
}
type documentBuilder struct {
	root, prefix string
	request      repoRequest
	source       []byte
	used         map[string]bool
	counts       map[string]int
	headings     []markdownHeading
	snippets     []markdownHeading
	budget       int
	linkBytes    int
	imageCount   int
}

var markdownParser = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
var languageToken = regexp.MustCompile(`^[0-9a-zA-Z_+#.-]{1,32}$`)
var admonition = regexp.MustCompile(`^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*(?:\n|$)`)

func renderDocument(content, root string, req repoRequest, prefix string) markdownDocument {
	content = strings.TrimPrefix(strings.ReplaceAll(content, "\r\n", "\n"), "\ufeff")
	// GFM pads short rows to the header width. Bound expansion before parsing.
	for _, line := range strings.Split(content, "\n") {
		if strings.Count(line, "|") > 96 && strings.Contains(line, "-") {
			return literalDocument(content)
		}
	}
	b := documentBuilder{root: root, prefix: prefix + "-heading-", request: req, source: []byte(content), used: map[string]bool{}, counts: map[string]int{}, budget: 32000}
	rootNode := markdownParser.Parse(text.NewReader(b.source))
	blocks := b.children(rootNode, 0)
	if b.budget < 0 {
		return literalDocument(content)
	}
	return markdownDocument{Blocks: blocks, Headings: b.headings, Snippets: b.snippets}
}

func literalDocument(s string) markdownDocument {
	return markdownDocument{Blocks: []markdownNode{{Kind: "code", Value: s, Label: "Markdown"}}}
}

// Keep the original heading's anchor on the release title when the notes
// start by repeating that title or its version prefix. Never drop rich text.
func releaseDocument(title, notes, root string, req repoRequest, prefix string) markdownDocument {
	doc := renderDocument(notes, root, req, prefix)
	if len(doc.Blocks) < 2 || len(doc.Headings) == 0 {
		return doc
	}
	first := doc.Blocks[0]
	if first.Kind != "heading" || first.Level > 2 {
		return doc
	}
	for _, child := range first.Children {
		if child.Kind != "" {
			return doc
		}
	}
	label := doc.Headings[0].Label
	if label != "" && (title == label || strings.HasPrefix(title, label+" · ")) {
		doc.TitleID = first.ID
		doc.Blocks = doc.Blocks[1:]
		doc.Headings = doc.Headings[1:]
	}
	return doc
}

func markdownText(raw []byte) string {
	return string(util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(raw))))
}

func (b *documentBuilder) children(parent ast.Node, depth int) []markdownNode {
	var nodes []markdownNode
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		b.budget--
		if b.budget < 0 || depth > 48 {
			b.budget = -1
			return nil
		}
		n := b.node(child, depth)
		nodes = append(nodes, n)
	}
	return nodes
}

func (b *documentBuilder) node(node ast.Node, depth int) markdownNode {
	var m markdownNode
	s := b.source
	switch n := node.(type) {
	case *ast.Text:
		m.Value = markdownText(n.Value(s))
		m.Break = n.HardLineBreak()
		if n.SoftLineBreak() {
			m.Value += "\n"
		}
	case *ast.String:
		m.Value = string(n.Value)
	case *ast.CodeSpan:
		m.Kind = "inline"
		var buf strings.Builder
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if piece, ok := c.(*ast.Text); ok {
				buf.Write(piece.Value(s))
			}
		}
		m.Value = strings.ReplaceAll(buf.String(), "\n", " ")
		return m
	case *ast.Emphasis:
		m.Kind = "em"
		if n.Level == 2 {
			m.Kind = "strong"
		}
	case *ext.Strikethrough:
		m.Kind = "strike"
	case *ast.Heading:
		m.Kind = "heading"
		m.Level = n.Level
		title := strings.TrimSpace(markdownText(n.Text(s)))
		base := b.prefix + headingSlug(title)
		m.ID = base
		for b.used[m.ID] {
			b.counts[base]++
			m.ID = base + "-" + strconv.Itoa(b.counts[base])
		}
		b.used[m.ID] = true
		b.headings = append(b.headings, markdownHeading{ID: m.ID, Label: title, Level: n.Level})
	case *ast.Paragraph:
		m.Kind = "p"
	case *ast.TextBlock:
		m.Kind = "group"
	case *ast.List:
		m.Kind = "ul"
		if n.IsOrdered() {
			m.Kind = "ol"
			m.Level = n.Start
		}
	case *ast.ListItem:
		m.Kind = "li"
	case *ext.TaskCheckBox:
		m.Kind = "task"
		m.Checked = n.IsChecked
	case *ast.Blockquote:
		m.Kind = "quote"
	case *ast.ThematicBreak:
		m.Kind = "rule"
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		m.Kind = "code"
		m.Value = strings.TrimSuffix(string(node.Lines().Value(s)), "\n")
		if fence, ok := n.(*ast.FencedCodeBlock); ok {
			lang := string(fence.Language(s))
			if languageToken.MatchString(lang) {
				m.Label = lang
			}
		}
		m.ID = strings.TrimSuffix(b.prefix, "-heading-") + "-code-" + strconv.Itoa(len(b.snippets)+1)
		firstLine, _, _ := strings.Cut(strings.TrimSpace(m.Value), "\n")
		label := []rune(firstLine)
		if len(label) > 60 {
			firstLine = string(label[:60]) + "…"
		}
		b.snippets = append(b.snippets, markdownHeading{ID: m.ID, Label: firstLine})
		return m
	case *ast.RawHTML:
		m.Value = string(n.Segments.Value(s))
	case *ast.HTMLBlock:
		m.Kind = "literal"
		m.Value = string(n.Text(s))
	case *ast.Link:
		m.Kind = "link"
		m.URL = b.destination(n.Destination, false)
	case *ast.AutoLink:
		m.Kind = "link"
		m.Value = string(n.Label(s))
		if n.AutoLinkType == ast.AutoLinkURL {
			m.URL = b.link(string(n.URL(s)), false)
		}
	case *ast.Image:
		m.Kind = "image"
		m.Value = markdownText(n.Text(s))
		m.URL = b.destination(n.Destination, true)
		return m
	case *ext.Table:
		m.Kind = "table"
	case *ext.TableHeader:
		m.Kind = "thead"
	case *ext.TableRow:
		m.Kind = "tr"
	case *ext.TableCell:
		m.Kind = "td"
		if _, ok := n.Parent().(*ext.TableHeader); ok {
			m.Kind = "th"
		}
		m.Label = n.Alignment.String()
	default:
		m.Kind = "group"
	}
	if node.HasChildren() {
		m.Children = b.children(node, depth+1)
	}
	if m.Kind == "quote" && len(m.Children) > 0 && m.Children[0].Kind == "p" {
		// Goldmark may split the marker into several adjacent text nodes.
		first := &m.Children[0]
		var plain strings.Builder
		i := 0
		for ; i < len(first.Children) && first.Children[i].Kind == ""; i++ {
			plain.WriteString(first.Children[i].Value)
			if strings.Contains(first.Children[i].Value, "\n") {
				i++
				break
			}
		}
		if match := admonition.FindStringSubmatch(plain.String()); match != nil {
			m.Label = match[1]
			first.Children = append([]markdownNode{{Value: strings.TrimPrefix(plain.String(), match[0])}}, first.Children[i:]...)
		}
		if len(m.Children) == 1 {
			m.Children = first.Children
		}
	}
	return m
}

// Bound repeated reference-style destinations independently of input size.
func (b *documentBuilder) destination(raw []byte, image bool) string {
	if len(raw) > 8192 || b.linkBytes >= 1<<20 || image && b.imageCount >= 32 {
		return ""
	}
	dest := b.link(markdownText(raw), image)
	b.linkBytes += len(raw) + len(dest)
	if image && dest != "" {
		b.imageCount++
	}
	return dest
}

func headingSlug(title string) string {
	var result strings.Builder
	for _, c := range strings.ToLower(strings.TrimSpace(title)) {
		if unicode.IsSpace(c) {
			result.WriteByte('-')
		} else if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '-' || c == '_' {
			result.WriteRune(c)
		}
	}
	return result.String()
}

// Relative links stay within this repository and are pinned to the content's
// commit, including when a release tag has subsequently moved.
func (b *documentBuilder) link(dest string, image bool) string {
	target, err := url.Parse(strings.TrimSpace(dest))
	if err != nil || target.Opaque != "" || strings.ContainsAny(target.Path, "\x00\\") {
		return ""
	}
	if target.Scheme != "" || target.Host != "" {
		if !image && (target.Scheme == "http" || target.Scheme == "https") && target.Hostname() != "" {
			return target.String()
		}
		return ""
	}
	if !image && target.Path == "" && target.Fragment != "" {
		return "#" + url.PathEscape(b.prefix+headingSlug(target.Fragment))
	}
	if !validOID(b.request.revision) || target.Path == "" {
		return ""
	}
	name := target.Path
	if strings.HasPrefix(name, "/") {
		name = path.Clean(strings.TrimLeft(name, "/"))
	} else {
		name = path.Join(path.Dir(b.request.path), name)
	}
	if name == ".." || strings.HasPrefix(name, "../") || len(name) > 4096 {
		return ""
	}
	if name == "." {
		name = ""
	}
	if image {
		switch strings.ToLower(path.Ext(name)) {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif":
			return extraURL(b.root, "doc-image", url.Values{"path": {name}, "rev": {b.request.revision}})
		}
		return ""
	}
	link := (repoRequest{branch: b.request.branch, revision: b.request.revision, path: name}).url(b.root)
	if target.Fragment != "" {
		fragment := target.Fragment
		if isMarkdown(name) && !lineFragment.MatchString(fragment) {
			fragment = "readme-heading-" + headingSlug(fragment)
		}
		link += "#" + url.PathEscape(fragment)
	}
	return link
}

var lineFragment = regexp.MustCompile(`^L[0-9]+(-L[0-9]+)?$`)
