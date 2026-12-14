package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const backupManifestName = "manifest.json"

type backupEntry struct {
	Directory bool   `json:"directory,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Digest    string `json:"sha256,omitempty"`
	Mode      uint32 `json:"mode"`
}

type backupManifest struct {
	Version int                    `json:"version"`
	Files   map[string]backupEntry `json:"files"`
}

func maintenanceCommand(args []string) error {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	data := flags.String("data", "", "service data directory")
	var action func() error
	switch args[0] {
	case "backup":
		output := flags.String("output", "", "new backup directory")
		action = func() error { return backupStore(*data, *output) }
	case "restore":
		input := flags.String("input", "", "backup directory")
		action = func() error { return restoreStore(*input, *data) }
	default:
		return fs.ErrInvalid
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fs.ErrInvalid
	}
	return action()
}

func snapshotPaths(source, target string) (string, string, error) {
	if source == "" || target == "" {
		return "", "", errors.New("source and destination directories are required")
	}
	from, err := filepath.Abs(source)
	if err == nil {
		from, err = filepath.EvalSymlinks(from)
	}
	if err != nil {
		return "", "", err
	}
	sourceInfo, err := os.Stat(from)
	if err != nil {
		return "", "", err
	}
	if !sourceInfo.IsDir() {
		return "", "", errors.New("source must be a directory")
	}
	to, err := filepath.Abs(target)
	if err != nil {
		return "", "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(to))
	if err != nil {
		return "", "", err
	}
	to = filepath.Join(dir, filepath.Base(to))
	for parent := dir; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil {
			return "", "", err
		}
		if os.SameFile(sourceInfo, info) {
			return "", "", errors.New("destination cannot be inside the source directory")
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	if err := checkAbsent(to); err != nil {
		return "", "", fmt.Errorf("destination must not exist: %w", err)
	}
	return from, to, nil
}

func backupStore(source, target string) error {
	source, target, err := snapshotPaths(source, target)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(source, storeMarker)); err != nil {
		return err
	}
	backend, err := openStore(source)
	if err != nil {
		return fmt.Errorf("stop the server before taking a backup: %w", err)
	}
	defer backend.close()
	if _, err = backend.readState(); err != nil {
		return err
	}
	if err = os.Mkdir(target, 0700); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(target)
		}
	}()
	files := filepath.Join(target, "files")
	if err = os.Mkdir(files, 0700); err != nil {
		return err
	}
	manifest := backupManifest{Version: 1, Files: make(map[string]backupEntry)}
	for _, name := range []string{storeMarker, "accounts", "repos", metadataFilename} {
		path := filepath.Join(source, name)
		if _, err = os.Lstat(path); name == metadataFilename && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err = copySnapshot(source, files, name, manifest.Files, nil); err != nil {
			return err
		}
	}
	output, err := os.OpenFile(filepath.Join(target, backupManifestName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(output).Encode(manifest)
	if err == nil {
		err = output.Sync()
	}
	if closeErr := output.Close(); err == nil {
		err = closeErr
	}
	done = err == nil
	return err
}

func restoreStore(source, target string) error {
	source, target, err := snapshotPaths(source, target)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(source, backupManifestName)
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("backup manifest must be a regular file")
	}
	input, err := os.Open(manifestPath)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(input, (128<<20)+1))
	input.Close()
	if err != nil {
		return err
	}
	if len(data) > 128<<20 {
		return errors.New("backup manifest is too large")
	}
	var manifest backupManifest
	if err = json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if manifest.Version != 1 || !manifest.Files["accounts"].Directory ||
		!manifest.Files["repos"].Directory || manifest.Files[storeMarker].Digest == "" {
		return errors.New("not a supported Local Git backup")
	}
	staged, err := os.MkdirTemp(filepath.Dir(target), ".localgit-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	files := filepath.Join(source, "files")
	info, err = os.Lstat(files)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("backup payload must be a directory")
	}
	parts, err := os.ReadDir(files)
	if err != nil {
		return err
	}
	seen := make(map[string]backupEntry)
	for _, part := range parts {
		name := part.Name()
		switch name {
		case storeMarker, "accounts", "repos", metadataFilename:
		default:
			return fmt.Errorf("unexpected backup root %q", name)
		}
		if err = copySnapshot(files, staged, name, seen, manifest.Files); err != nil {
			return err
		}
	}
	if len(seen) != len(manifest.Files) {
		return errors.New("backup is missing files or directories")
	}
	backend, err := openStore(staged)
	if err != nil {
		return err
	}
	_, err = backend.readState()
	backend.close()
	if err != nil {
		return err
	}
	// Reserve the name exclusively. Rename then replaces only our empty reservation.
	if err = os.Mkdir(target, 0700); err != nil {
		return fmt.Errorf("destination must not exist: %w", err)
	}
	reservation, err := os.Lstat(target)
	if err != nil || !reservation.IsDir() {
		return errors.New("restore reservation was replaced")
	}
	// The OS rename primitive can replace an empty directory we reserved.
	// Go 1.19's os.Rename rejects an existing directory before invoking it.
	if err = syscall.Rename(staged, target); err != nil {
		if current, statErr := os.Lstat(target); statErr == nil && os.SameFile(reservation, current) {
			os.Remove(target)
		}
		return err
	}
	return nil
}

func copySnapshot(source, target, start string, actual, expected map[string]backupEntry) error {
	return filepath.WalkDir(filepath.Join(source, start), func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		output := filepath.Join(target, relative)
		key := filepath.ToSlash(relative)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		record := backupEntry{Directory: entry.IsDir(), Mode: uint32(info.Mode().Perm() & 0700)}
		if record.Directory {
			if err = os.Mkdir(output, 0700); err != nil {
				return err
			}
		} else {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("only regular backup files are supported: %s", key)
			}
			record.Mode = 0600 | record.Mode&0100
			record.Size, record.Digest, err = copyBackupFile(path, output, fs.FileMode(record.Mode))
			if err != nil {
				return err
			}
		}
		if record.Directory {
			record.Mode = 0700
		}
		if expected != nil && expected[key] != record {
			return fmt.Errorf("backup verification failed at %s", key)
		}
		actual[key] = record
		return nil
	})
}

func copyBackupFile(source, target string, mode fs.FileMode) (int64, string, error) {
	input, err := os.Open(source)
	if err != nil {
		return 0, "", err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return 0, "", err
	}
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(output, digest), input)
	if err == nil {
		err = output.Sync()
	}
	if closeErr := output.Close(); err == nil {
		err = closeErr
	}
	return size, hex.EncodeToString(digest.Sum(nil)), err
}
