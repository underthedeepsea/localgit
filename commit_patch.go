package main

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	diffByteLimit = 192 << 10
	diffLineLimit = 1600
	diffInline    = 6
	diffFileLimit = 300
)

var hunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$`)
var diffGlobEscapes = strings.NewReplacer("\\", "\\\\", "[", "\\[", "*", "\\*", "?", "\\?")

type patchLine struct {
	Before int
	After  int
	Marker string
	Kind   string
	Text   string
}

type patchHunk struct {
	Header string
	Lines  []patchLine
}

type filePatch struct {
	Hunks   []patchHunk
	Added   int
	Removed int
	Notice  string
	Copy    string
}

func (repo repository) filePatch(ctx context.Context, parent, oid string, change commitChange) (filePatch, error) {
	var paths []string
	if change.OldPath != "" {
		paths = append(paths, exactDiffPath(change.OldPath))
	}
	if change.NewPath != "" && change.NewPath != change.OldPath {
		paths = append(paths, exactDiffPath(change.NewPath))
	}
	options := []string{"--patch", "--no-color", "-U3", "-M", "-l500"}
	data, err := repo.read(ctx, diffByteLimit, diffArguments(parent, oid, options, paths...)...)
	if errors.Is(err, errObjectLimit) {
		return filePatch{Notice: "此文件的差异超过 192 KiB，无法在网页中完整显示。"}, nil
	}
	if err != nil {
		return filePatch{}, err
	}
	if !utf8.Valid(data) {
		return filePatch{Notice: "此文件的差异使用非 UTF-8 编码，无法在网页中显示。"}, nil
	}
	patch, err := parseGitPatch(string(data))
	if errors.Is(err, errObjectLimit) {
		return filePatch{Notice: "此文件的差异超过 1600 行，无法在网页中完整显示。"}, nil
	}
	if err != nil {
		return filePatch{}, err
	}
	if len(patch.Hunks) != 0 && patch.Notice == "" {
		patch.Copy = base64.StdEncoding.EncodeToString(data)
	}
	if patch.Notice != "" || len(patch.Hunks) != 0 {
		return patch, nil
	}
	switch {
	case change.Status == 'A':
		patch.Notice = "新增空文件。"
	case change.Status == 'D':
		patch.Notice = "删除空文件。"
	case change.OldMode != change.NewMode:
		patch.Notice = "文件模式发生变化，内容相同。"
	default:
		patch.Notice = "文件内容未改变。"
	}
	return patch, nil
}

func exactDiffPath(path string) string {
	// A one-byte character class forces Git to run a full glob match.
	// A plain pathspec also matches descendants when a file becomes a directory.
	at := len(path) - 1
	return ":(top,glob)" + diffGlobEscapes.Replace(path[:at]) + "[\\" + path[at:] + "]"
}

func parseGitPatch(data string) (filePatch, error) {
	var patch filePatch
	var hunk *patchHunk
	var before, after, beforeLeft, afterLeft, lineCount int
	for _, line := range strings.Split(strings.TrimSuffix(data, "\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if beforeLeft == 0 && afterLeft == 0 && strings.HasPrefix(line, "@@ ") {
			var err error
			before, beforeLeft, after, afterLeft, err = parseHunkHeader(line)
			if err != nil {
				return filePatch{}, err
			}
			patch.Hunks = append(patch.Hunks, patchHunk{Header: line})
			hunk = &patch.Hunks[len(patch.Hunks)-1]
			continue
		}
		if hunk != nil && strings.HasPrefix(line, "\\ ") {
			hunk.Lines = append(hunk.Lines, patchLine{Kind: "note", Text: "文件末尾没有换行符"})
		} else if beforeLeft != 0 || afterLeft != 0 {
			if len(line) == 0 {
				return filePatch{}, errors.New("invalid empty Git patch line")
			}
			row := patchLine{Text: line[1:]}
			switch line[0] {
			case ' ':
				row.Before, row.After = before, after
				before, after = before+1, after+1
				beforeLeft, afterLeft = beforeLeft-1, afterLeft-1
			case '+':
				row.After, row.Kind, row.Marker = after, "added", "+"
				after, afterLeft = after+1, afterLeft-1
				patch.Added++
			case '-':
				row.Before, row.Kind, row.Marker = before, "removed", "−"
				before, beforeLeft = before+1, beforeLeft-1
				patch.Removed++
			default:
				return filePatch{}, errors.New("invalid Git patch line indicator")
			}
			if beforeLeft < 0 || afterLeft < 0 {
				return filePatch{}, errors.New("Git patch hunk line count mismatch")
			}
			hunk.Lines = append(hunk.Lines, row)
		} else {
			hunk = nil
			if strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch" {
				patch.Notice = "二进制文件发生变化，网页不显示逐行差异。"
			}
			continue
		}
		lineCount++
		if lineCount > diffLineLimit {
			return filePatch{}, errObjectLimit
		}
	}
	if beforeLeft != 0 || afterLeft != 0 {
		return filePatch{}, errors.New("incomplete Git patch hunk")
	}
	return patch, nil
}

func parseHunkHeader(line string) (before, beforeCount, after, afterCount int, err error) {
	matches := hunkHeader.FindStringSubmatch(line)
	if matches == nil {
		return 0, 0, 0, 0, errors.New("invalid Git patch header")
	}
	values := [4]int{}
	for i, value := range matches[1:] {
		if value == "" {
			values[i] = 1
			continue
		}
		number, err := strconv.Atoi(value)
		if err != nil {
			return 0, 0, 0, 0, errors.New("invalid Git patch range")
		}
		values[i] = number
	}
	return values[0], values[1], values[2], values[3], nil
}
