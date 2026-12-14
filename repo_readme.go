package main

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type repoReadme struct {
	Name   string
	URL    string
	Notice string
	Blocks []readmeBlock
}

type readmeBlock struct {
	Kind  string
	Level int
	ID    string
	Raw   string
	Text  []readmeInline
	Items [][]readmeInline
}

type readmeInline struct {
	Kind string
	Text string
	URL  string
}

func (repo repository) readme(ctx context.Context, root string, req repoRequest, entries []treeEntry) (*repoReadme, error) {
	for _, name := range []string{"README.md", "README.markdown", "README.mdown", "README", "README.txt"} {
		for _, entry := range entries {
			if entry.Kind != "blob" || !strings.EqualFold(entry.Name, name) {
				continue
			}
			link := repoRequest{branch: req.branch, revision: req.revision, path: entry.Name}
			readme := &repoReadme{Name: displayGitName(entry.Name), URL: link.url(root)}
			preview, err := repo.blob(ctx, entry.OID)
			if err != nil {
				return nil, err
			}
			readme.Notice = preview.notice
			if readme.Notice != "" {
				return readme, nil
			}
			if strings.HasSuffix(strings.ToLower(entry.Name), ".txt") {
				readme.Blocks = []readmeBlock{{Kind: "code", Raw: strings.Join(preview.lines, "\n")}}
			} else {
				readme.Blocks = parseReadme(preview.lines, func(destination string) string {
					return readmeLink(root, req, destination)
				})
			}
			return readme, nil
		}
	}
	return nil, nil
}

var (
	readmeHeading       = regexp.MustCompile(`^(#{1,6})[ \t]+(.+)$`)
	readmeOrdered       = regexp.MustCompile(`^[0-9]{1,9}[.)][ \t]+(.+)$`)
	readmeInlinePattern = regexp.MustCompile("`([^`]+)`" + `|(!?)\[([^\]]*)\]\(\s*(<[^>\n]+>|[^)\n]+)\s*\)|\*\*([^*\n]+)\*\*|\*([^*\n]+)\*`)
)

func readmeLine(line string) (kind string, level int, text string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", 0, ""
	}
	if line[0] == 0x60 || line[0] == '~' {
		marker := line[0]
		count := len(line) - len(strings.TrimLeft(line, string(marker)))
		if count >= 3 {
			return "fence", count, line
		}
	}
	if heading := readmeHeading.FindStringSubmatch(line); heading != nil {
		text := heading[2]
		if trimmed := strings.TrimRight(text, "#"); strings.HasSuffix(trimmed, " ") || strings.HasSuffix(trimmed, "\t") {
			text = strings.TrimSpace(trimmed)
		}
		return "heading", len(heading[1]), text
	}
	if len(line) > 2 && strings.ContainsRune("*-+", rune(line[0])) && (line[1] == ' ' || line[1] == '\t') {
		return "unordered", 0, strings.TrimSpace(line[2:])
	}
	if ordered := readmeOrdered.FindStringSubmatch(line); ordered != nil {
		return "ordered", 0, ordered[1]
	}
	if line[0] == '>' {
		return "quote", 0, strings.TrimSpace(line[1:])
	}
	return "paragraph", 0, line
}

func parseReadme(lines []string, link func(string) string) []readmeBlock {
	var blocks []readmeBlock
	headings := make(map[string]bool)
	counts := make(map[string]int)
	for i := 0; i < len(lines); {
		kind, level, text := readmeLine(lines[i])
		i++
		if kind == "" {
			continue
		}
		block := readmeBlock{Kind: kind, Level: level}
		switch kind {
		case "fence":
			start := i
			for i < len(lines) {
				row := strings.TrimSpace(lines[i])
				if strings.HasPrefix(row, text[:level]) && strings.Trim(row, text[:1]) == "" {
					break
				}
				i++
			}
			block.Kind, block.Raw = "code", strings.Join(lines[start:i], "\n")
			if i < len(lines) {
				i++
			}
		case "heading":
			block.Text = inlineReadme(text, link)
			var name strings.Builder
			for _, token := range block.Text {
				name.WriteString(token.Text)
			}
			base := headingID(name.String())
			block.ID = base
			for headings[block.ID] {
				counts[base]++
				block.ID = base + "-" + strconv.Itoa(counts[base])
			}
			headings[block.ID] = true
		case "ordered", "unordered":
			block.Items = append(block.Items, inlineReadme(text, link))
			for i < len(lines) {
				next, _, item := readmeLine(lines[i])
				if next != kind {
					break
				}
				block.Items = append(block.Items, inlineReadme(item, link))
				i++
			}
		default:
			paragraph := []string{text}
			for i < len(lines) {
				next, _, row := readmeLine(lines[i])
				if next != kind {
					break
				}
				paragraph = append(paragraph, row)
				i++
			}
			block.Text = inlineReadme(strings.Join(paragraph, " "), link)
		}
		blocks = append(blocks, block)
	}
	return blocks
}

func inlineReadme(text string, link func(string) string) []readmeInline {
	var tokens []readmeInline
	previous := 0
	for _, match := range readmeInlinePattern.FindAllStringSubmatchIndex(text, -1) {
		if match[0] > previous {
			tokens = append(tokens, readmeInline{Text: text[previous:match[0]]})
		}
		part := func(start int) string { return text[match[start]:match[start+1]] }
		switch {
		case match[2] >= 0:
			tokens = append(tokens, readmeInline{Kind: "code", Text: part(2)})
		case match[4] >= 0:
			token := readmeInline{Text: part(6)}
			if part(4) != "!" {
				token.URL = link(part(8))
			}
			tokens = append(tokens, token)
		case match[10] >= 0:
			tokens = append(tokens, readmeInline{Kind: "strong", Text: part(10)})
		case match[12] >= 0:
			tokens = append(tokens, readmeInline{Kind: "em", Text: part(12)})
		}
		previous = match[1]
	}
	if previous < len(text) {
		tokens = append(tokens, readmeInline{Text: text[previous:]})
	}
	return tokens
}

func headingID(text string) string {
	var result strings.Builder
	result.WriteString("readme-heading-")
	for _, c := range strings.ToLower(strings.TrimSpace(text)) {
		if unicode.IsSpace(c) {
			result.WriteByte('-')
		} else if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '-' || c == '_' {
			result.WriteRune(c)
		}
	}
	return result.String()
}

func readmeLink(root string, req repoRequest, destination string) string {
	destination = strings.TrimSpace(destination)
	if end := strings.IndexByte(destination, '>'); strings.HasPrefix(destination, "<") && end > 0 {
		destination = destination[1:end]
	} else if space := strings.IndexAny(destination, " \t"); space >= 0 {
		title := strings.TrimSpace(destination[space:])
		if len(title) >= 2 && (title[0] == '"' || title[0] == '\'') && title[len(title)-1] == title[0] {
			destination = destination[:space]
		}
	}
	target, err := url.Parse(destination)
	if err != nil || target.Opaque != "" || strings.ContainsRune(target.Path, 0) {
		return ""
	}
	if target.Scheme != "" || target.Host != "" {
		if (target.Scheme == "http" || target.Scheme == "https") && target.Host != "" {
			return target.String()
		}
		return ""
	}
	if target.Path == "" && target.Fragment != "" {
		return "#" + url.PathEscape(headingID(target.Fragment))
	}
	name := path.Clean(strings.TrimLeft(target.Path, "/"))
	if name == ".." || strings.HasPrefix(name, "../") {
		return ""
	}
	if name == "." {
		name = ""
	}
	link := (repoRequest{branch: req.branch, revision: req.revision, path: name}).url(root)
	if target.Fragment != "" {
		link += "#" + url.PathEscape(target.Fragment)
	}
	return link
}
