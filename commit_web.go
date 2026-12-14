package main

import (
	"context"
	"errors"
	"strconv"
)

type changedFile struct {
	commitChange
	Index    int
	Label    string
	Class    string
	Name     string
	From     string
	URL      string
	Selected bool
	Mode     string
	Patch    filePatch
	Review   bool
	OldNotes map[int][]noteView
	NewNotes map[int][]noteView
}

func (file *changedFile) addLineNotes(pull *pullRecord, reviewBase string, notes []noteView) {
	for _, note := range notes {
		if note.Base != pull.BaseOID || note.Head != pull.HeadOID || note.Line == 0 {
			continue
		}
		switch {
		case note.Side == "old" && note.OID == reviewBase && note.path() == file.OldPath:
			if file.OldNotes == nil {
				file.OldNotes = make(map[int][]noteView)
			}
			file.OldNotes[note.Line] = append(file.OldNotes[note.Line], note)
		case note.Side == "new" && note.OID == pull.HeadOID && note.path() == file.NewPath:
			if file.NewNotes == nil {
				file.NewNotes = make(map[int][]noteView)
			}
			file.NewNotes[note.Line] = append(file.NewNotes[note.Line], note)
		}
	}
}

type commitDetail struct {
	commitSummary
	Message       string
	MessageNotice string
	Parents       []repoLink
	Files         []changedFile
	FileCount     int
	FilesNotice   string
	Diffs         []changedFile
	DiffNotice    string
	AllFiles      string
}

func (repo repository) browseCommit(ctx context.Context, browse *repoBrowser, target repoRequest) error {
	metadata, err := repo.history(ctx, target.revision, 0, 1)
	if err != nil {
		return err
	}
	if len(metadata) != 1 {
		return errObjectMissing
	}
	detail := &commitDetail{commitSummary: metadata[0]}
	browse.Detail = detail

	parents, err := repo.commitParents(ctx, target.revision)
	if err != nil {
		return err
	}
	for _, parent := range parents {
		link := repoRequest{revision: parent, branch: target.branch, commit: true}
		detail.Parents = append(detail.Parents, repoLink{Name: parent[:8], URL: link.url(browse.Root)})
	}
	body, err := repo.commitBody(ctx, target.revision)
	if errors.Is(err, errObjectLimit) {
		detail.MessageNotice = "提交说明超过 64 KiB，无法在网页中完整显示。"
	} else if err != nil {
		return err
	} else {
		detail.Message = body
	}
	var firstParent string
	if len(parents) != 0 {
		firstParent = parents[0]
	}
	return repo.browseChanges(ctx, detail, firstParent, target.revision, target.file, func(file int) string {
		request := target
		request.file = file
		return request.url(browse.Root)
	})
}

func (repo repository) browseChanges(ctx context.Context, detail *commitDetail, base, head string, selected int, fileURL func(int) string) error {
	changes, err := repo.commitChanges(ctx, base, head)
	if errors.Is(err, errObjectLimit) {
		detail.FilesNotice = "变更文件清单超过预览限制。"
		return nil
	}
	if err != nil {
		return err
	}
	detail.FileCount = len(changes)
	if len(changes) > diffFileLimit {
		changes = changes[:diffFileLimit]
		detail.FilesNotice = "显示前 300 个变更文件。"
	}
	if selected > len(changes) {
		return errObjectMissing
	}

	if selected > 0 {
		detail.AllFiles = fileURL(0)
	} else if len(changes) > diffInline {
		detail.DiffNotice = "当前展开前 6 个文件。点击变更清单中的文件，查看对应差异。"
	}
	for i, change := range changes {
		file := changedFile{commitChange: change, Index: i + 1}
		file.Label, file.Class = changeLabel(change.Status)
		file.Name = displayGitName(change.NewPath)
		if change.NewPath == "" {
			file.Name = displayGitName(change.OldPath)
		} else if change.OldPath != "" && change.OldPath != change.NewPath {
			file.From = displayGitName(change.OldPath)
		}
		file.Selected = selected == file.Index
		inline := selected == 0 && file.Index <= diffInline
		view := 0
		if !inline {
			view = file.Index
		}
		file.URL = fileURL(view) + "#file-" + strconv.Itoa(file.Index)
		detail.Files = append(detail.Files, file)
		if !inline && !file.Selected {
			continue
		}
		if change.OldMode != "000000" && change.NewMode != "000000" && change.OldMode != change.NewMode {
			file.Mode = change.OldMode + " → " + change.NewMode
		}
		file.Patch, err = repo.filePatch(ctx, base, head, change)
		if err != nil {
			return err
		}
		detail.Diffs = append(detail.Diffs, file)
	}
	return nil
}

func changeLabel(kind byte) (string, string) {
	switch kind {
	case 'A':
		return "新增", "addition"
	case 'D':
		return "删除", "deletion"
	case 'R':
		return "重命名", "rename"
	case 'C':
		return "复制", "rename"
	case 'T':
		return "类型变更", "modified"
	default:
		return "修改", "modified"
	}
}
