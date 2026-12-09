package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
)

type commitChange struct {
	Status  byte
	OldPath string
	NewPath string
	OldMode string
	NewMode string
}

func (repo repository) commitParents(ctx context.Context, oid string) ([]string, error) {
	data, err := repo.read(ctx, 256<<10, "rev-list", "--parents", "-n", "1", oid, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 || fields[0] != oid {
		return nil, errors.New("invalid Git commit parent list")
	}
	for _, parent := range fields[1:] {
		if !validOID(parent) {
			return nil, errors.New("invalid Git commit parent hash")
		}
	}
	return fields[1:], nil
}

func (repo repository) commitBody(ctx context.Context, oid string) (string, error) {
	body, err := repo.read(ctx, 64<<10, "show", "-s", "--no-show-signature", "--no-notes",
		"--encoding=UTF-8", "--format=%b", oid, "--")
	return strings.TrimRight(strings.ToValidUTF8(string(body), "\uFFFD"), "\r\n"), err
}

func diffArguments(parent, oid string, options []string, paths ...string) []string {
	args := []string{"diff-tree", "-r", "--no-commit-id", "--no-ext-diff", "--no-textconv"}
	args = append(args, options...)
	if parent == "" {
		args = append(args, "--root")
	} else {
		args = append(args, parent)
	}
	args = append(args, oid, "--")
	return append(args, paths...)
}

func (repo repository) commitChanges(ctx context.Context, parent, oid string) ([]commitChange, error) {
	options := []string{"--raw", "-z", "--no-abbrev", "-M", "-l500"}
	data, err := repo.read(ctx, 1<<20, diffArguments(parent, oid, options)...)
	if err != nil || len(data) == 0 {
		return nil, err
	}
	if data[len(data)-1] != 0 {
		return nil, errors.New("incomplete Git change record")
	}
	tokens := bytes.Split(data[:len(data)-1], []byte{0})
	changes := make([]commitChange, 0, len(tokens)/2)
	for i := 0; i < len(tokens); {
		metadata := strings.Fields(string(tokens[i]))
		if len(metadata) != 5 || !strings.HasPrefix(metadata[0], ":") ||
			!validOID(metadata[2]) || !validOID(metadata[3]) || i+1 >= len(tokens) || len(tokens[i+1]) == 0 {
			return nil, errors.New("invalid Git change record")
		}
		change := commitChange{
			Status: metadata[4][0], OldMode: strings.TrimPrefix(metadata[0], ":"), NewMode: metadata[1],
		}
		path := string(tokens[i+1])
		i += 2
		switch change.Status {
		case 'A':
			change.NewPath = path
		case 'D':
			change.OldPath = path
		case 'C', 'R':
			if i >= len(tokens) || len(tokens[i]) == 0 {
				return nil, errors.New("missing Git change destination")
			}
			change.OldPath, change.NewPath = path, string(tokens[i])
			i++
		default:
			change.OldPath, change.NewPath = path, path
		}
		changes = append(changes, change)
	}
	return changes, nil
}
