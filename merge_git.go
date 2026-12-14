package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func (repo repository) prBase(ctx context.Context, base, head string) (string, error) {
	output, err := repo.read(ctx, 128, "merge-base", base, head)
	if exitStatus(err, 1) {
		return "", userCollab(errNoCommonBase)
	}
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(string(output))
	if !validOID(oid) {
		return "", errors.New("invalid Git merge base")
	}
	return oid, nil
}

func (repo repository) refreshPull(ctx context.Context, pull *pullRecord) error {
	base, err := repo.version(ctx, "branch:"+pull.Base)
	if errors.Is(err, errObjectMissing) {
		return userCollab(errDiscussionInput)
	} else if err != nil {
		return err
	}
	head, err := repo.version(ctx, "branch:"+pull.Head)
	if errors.Is(err, errObjectMissing) {
		return userCollab(errDiscussionInput)
	} else if err != nil {
		return err
	}
	if _, err = repo.prBase(ctx, base, head); err != nil {
		return err
	}
	pull.BaseOID, pull.HeadOID = base, head
	return nil
}

func mergeMarker(id int) string { return "refs/localgit/merges/" + strconv.Itoa(id) }

func (repo repository) pinPull(ctx context.Context, pull pullRecord) error {
	prefix := fmt.Sprintf("refs/localgit/pulls/%d/%s-%s/", pull.ID, pull.BaseOID, pull.HeadOID)
	cmd := repo.git.command(ctx, "--no-replace-objects", "--git-dir="+repo.dir, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("update %sbase %s\nupdate %shead %s\n", prefix, pull.BaseOID, prefix, pull.HeadOID))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pin pull versions: %w: %s", err, out)
	}
	return nil
}

func (repo repository) mergedPull(ctx context.Context, id int) (string, error) {
	output, err := repo.read(ctx, 128, "show-ref", "--verify", "--hash", "--", mergeMarker(id))
	if exitStatus(err, 128) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func (repo repository) mergeMarkers(ctx context.Context) (map[int]string, error) {
	output, err := repo.read(ctx, 512<<10, "for-each-ref", "--format=%(refname:strip=3) %(objectname)", "refs/localgit/merges/")
	if err != nil {
		return nil, err
	}
	result := make(map[int]string)
	for _, line := range strings.Split(string(output), "\n") {
		id, oid, ok := strings.Cut(line, " ")
		if number, err := strconv.Atoi(id); ok && err == nil && validOID(oid) {
			result[number] = oid
		}
	}
	return result, nil
}

func (repo repository) mergePull(ctx context.Context, pull pullRecord, actor string, dataLock *os.File, objectMiB int) error {
	current := pull
	if err := repo.refreshPull(ctx, &current); err != nil {
		return err
	}
	if current.BaseOID != pull.BaseOID || current.HeadOID != pull.HeadOID {
		return userCollab(errStalePull)
	}
	common, err := repo.prBase(ctx, pull.BaseOID, pull.HeadOID)
	if err != nil {
		return err
	}
	next := pull.HeadOID
	if common == pull.HeadOID {
		next = pull.BaseOID
	} else if common != pull.BaseOID {
		tree, err := repo.read(ctx, 256<<10, "merge-tree", "--write-tree", pull.BaseOID, pull.HeadOID)
		if exitStatus(err, 1) {
			return userCollab(errMergeConflict)
		}
		if exitStatus(err, 129) {
			return userCollab(errMergeUnavailable)
		}
		if err != nil {
			return err
		}
		treeOID := strings.TrimSpace(string(tree))
		if !validOID(treeOID) {
			return errors.New("invalid Git merge result")
		}
		cmd := repo.git.command(ctx, "--no-replace-objects", "--git-dir="+repo.dir, "commit-tree", treeOID, "-p", pull.BaseOID, "-p", pull.HeadOID, "-m", "Merge pull request #"+strconv.Itoa(pull.ID)+": "+pull.Title)
		cmd.Env = append(append([]string{}, cmd.Env...), "GIT_AUTHOR_NAME="+actor, "GIT_AUTHOR_EMAIL="+actor+"@localgit.invalid",
			"GIT_COMMITTER_NAME="+actor, "GIT_COMMITTER_EMAIL="+actor+"@localgit.invalid")
		data, err := cmd.Output()
		if err != nil {
			return err
		}
		next = strings.TrimSpace(string(data))
		if !validOID(next) {
			return errors.New("invalid Git merge commit")
		}
	}
	if objectMiB > 0 {
		used, err := storageKiB(ctx, repo.dir+"/objects")
		if err != nil {
			return err
		}
		if used > int64(objectMiB)*1024 {
			return userCollab(errors.New("仓库的 Git 对象已超过容量上限，无法更新分支。"))
		}
	}
	return repo.updateMergeRefs(ctx, pull, next, dataLock)
}

func (repo repository) updateMergeRefs(ctx context.Context, pull pullRecord, next string, dataLock *os.File) error {
	// A disconnect or terminal interrupt cannot stop a transaction once admitted.
	cmd := repo.git.command(context.Background(), "--no-replace-objects", "--git-dir="+repo.dir, "update-ref", "--stdin")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{dataLock}
	cmd.Stdin = strings.NewReader(fmt.Sprintf("start\nverify refs/heads/%s %s\nupdate refs/heads/%s %s %s\ncreate %s %s\nprepare\ncommit\n",
		pull.Head, pull.HeadOID, pull.Base, next, pull.BaseOID, mergeMarker(pull.ID), next))
	if err := ctx.Err(); err != nil {
		return err
	}
	if data, err := cmd.CombinedOutput(); err != nil {
		if strings.Contains(string(data), "cannot lock ref") || strings.Contains(string(data), "reference already exists") {
			return userCollab(errStalePull)
		}
		return fmt.Errorf("update merge refs: %w: %s", err, data)
	}
	return nil
}

func (repo repository) lineComment(ctx context.Context, pull pullRecord, form url.Values) (discussionNote, error) {
	base, err := repo.prBase(ctx, pull.BaseOID, pull.HeadOID)
	if err != nil {
		return discussionNote{}, err
	}
	index, indexErr := strconv.Atoi(form.Get("file"))
	number, lineErr := strconv.Atoi(form.Get("line"))
	side := form.Get("side")
	if indexErr != nil || lineErr != nil || index < 1 || index > diffFileLimit || number < 1 || (side != "old" && side != "new") {
		return discussionNote{}, userCollab(errDiscussionInput)
	}
	changes, err := repo.commitChanges(ctx, base, pull.HeadOID)
	if err != nil {
		return discussionNote{}, err
	}
	if index > len(changes) {
		return discussionNote{}, userCollab(errDiscussionInput)
	}
	change := changes[index-1]
	patch, err := repo.filePatch(ctx, base, pull.HeadOID, change)
	if err != nil {
		return discussionNote{}, err
	}
	for _, hunk := range patch.Hunks {
		for _, line := range hunk.Lines {
			if (side == "old" && number == line.Before) || (side == "new" && number == line.After) {
				path, oid := change.NewPath, pull.HeadOID
				if side == "old" {
					path, oid = change.OldPath, base
				}
				note := discussionNote{OID: oid, Base: pull.BaseOID, Head: pull.HeadOID, Side: side, Line: number}
				note.setPath(path)
				return note, nil
			}
		}
	}
	return discussionNote{}, userCollab(errDiscussionInput)
}
