package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// nas is an internal interface for the Linux launcher. The mount is private to
// the container. Never open a plain store as a fallback if the mount is absent.
func nasCommand(args []string) error {
	if len(args) != 1 {
		return errors.New("use the Linux launcher in deploy/nas (init, migrate, serve or verify)")
	}
	const clear = "/run/orbit/plain"
	switch args[0] {
	case "check-config":
		return validateCipherConfig("/nas/store/gocryptfs.conf")
	case "check-pending":
		return validateCipherConfig("/nas/.pending/gocryptfs.conf")
	}
	if err := checkFUSE(clear); err != nil {
		return err
	}
	return nasAction(args[0], filepath.Join(clear, "data"), "/legacy")
}

func checkFUSE(mount string) error {
	var st syscall.Statfs_t
	info, err := os.Lstat(mount)
	if runtime.GOOS != "linux" || err != nil || !info.IsDir() || syscall.Statfs(mount, &st) != nil || int64(st.Type) != 0x65735546 {
		return errors.New("encrypted FUSE volume unavailable, refusing to use plaintext storage")
	}
	return nil
}

func validateCipherConfig(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return errors.New("missing or invalid encrypted volume config")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var conf struct {
		Version      int
		FeatureFlags []string
		EncryptedKey []byte
	}
	if json.Unmarshal(b, &conf) != nil || conf.Version != 2 || len(conf.EncryptedKey) == 0 {
		return errors.New("invalid gocryptfs config")
	}
	flags := map[string]bool{}
	for _, flag := range conf.FeatureFlags {
		flags[flag] = true
	}
	if flags["PlaintextNames"] || !flags["EMENames"] || !flags["DirIV"] || !flags["GCMIV128"] {
		return errors.New("expected encrypted filenames and authenticated file content")
	}
	return nil
}

func nasAction(op, target, legacy string) error {
	switch op {
	case "init":
		if err := checkAbsent(target); err != nil {
			return err
		}
		s, err := openStore(target)
		if err != nil {
			return err
		}
		s.close()
		return nil
	case "import", "compare":
		return copyOrCompareNAS(legacy, target, op == "import")
	case "serve", "verify":
		if err := checkNASLayout(target); err != nil {
			return err
		}
		if op == "serve" {
			// openStore recovers interrupted moves under its exclusive lock.
			// readState before openStore would prevent that recovery.
			return run("127.0.0.1:8080", target)
		}
		if _, err := (&store{root: target}).readState(); err != nil {
			return err
		}
		_, err := nasManifest(target)
		return err
	}
	return errors.New("unknown NAS operation")
}

func checkNASLayout(dir string) error {
	for _, name := range []string{"", "accounts", "repos"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.IsDir() {
			return errors.New("missing Orbit directory, refusing to create a new store")
		}
	}
	marker := filepath.Join(dir, storeMarker)
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(storeSignature)) {
		return errors.New("missing Orbit signature")
	}
	contents, err := os.ReadFile(marker)
	if err != nil || string(contents) != storeSignature {
		return errors.New("Orbit signature mismatch")
	}
	if info, err := os.Lstat(filepath.Join(dir, metadataFilename)); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("invalid state file")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

// A shared lock works on a read-only NFS source and conflicts with Orbit's
// exclusive store lock. Do not call openStore on the old volume: it performs
// startup recovery and clears staging. Only persistent backup roots migrate.
func copyOrCompareNAS(source, target string, copying bool) error {
	if err := checkNASLayout(source); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(source, storeMarker), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("stop the old service and ensure the NAS supports advisory locks: %w", err)
	}
	if _, err = (&store{root: source}).readState(); err != nil {
		return err
	}
	if copying {
		if _, _, err = snapshotPaths(source, target); err != nil {
			return err
		}
		if err = os.Mkdir(target, 0700); err != nil {
			return err
		}
		records := map[string]backupEntry{}
		for _, name := range []string{storeMarker, "accounts", "repos", metadataFilename} {
			if _, err = os.Lstat(filepath.Join(source, name)); name == metadataFilename && os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if err = copySnapshot(source, target, name, records, nil); err != nil {
				return err
			}
		}
		return os.Mkdir(filepath.Join(target, "staging"), 0700)
	}
	if err = checkNASLayout(target); err != nil {
		return err
	}
	old, err := nasManifest(source)
	if err != nil {
		return err
	}
	current, err := nasManifest(target)
	if err != nil {
		return err
	}
	if len(old) != len(current) {
		return errors.New("migration verification: file count mismatch")
	}
	for key, entry := range old {
		if other, ok := current[key]; !ok || other != entry {
			return errors.New("migration verification: path, type, size, permissions or content mismatch")
		}
	}
	return nil
}

type nasEntry struct {
	dir, exec bool
	size      int64
	hash      [sha256.Size]byte
}

func nasManifest(root string) (map[string]nasEntry, error) {
	result := map[string]nasEntry{}
	for _, name := range []string{storeMarker, "accounts", "repos", metadataFilename} {
		if _, err := os.Lstat(filepath.Join(root, name)); name == metadataFilename && os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(filepath.Join(root, name), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			item := nasEntry{dir: entry.IsDir()}
			if !entry.IsDir() {
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() {
					return errors.New("unexpected non-regular file in Orbit store")
				}
				f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
				if err != nil {
					return err
				}
				defer f.Close()
				item.exec = info.Mode().Perm()&0100 != 0
				h := sha256.New()
				item.size, err = io.Copy(h, f)
				if err != nil {
					return err
				}
				copy(item.hash[:], h.Sum(nil))
				if item.size != info.Size() {
					return errors.New("file size changed during verification")
				}
			}
			result[rel] = item
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
