package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNASMigration(t *testing.T) {
	old := testStore(t)
	user, err := newPasswordRecord("migration-only-not-real")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	must(old.createAccount("alice", user))
	git, err := findGit()
	must(err)
	must(old.createRepo(context.Background(), git, "alice", "private"))
	must(old.changeState(func(s *serviceState) error {
		s.Releases = map[string]map[string]releaseRecord{"alice/private": {"v1": {Tag: "v1", Notes: "test release"}}}
		return nil
	}))
	must(os.MkdirAll(filepath.Join(old.root, "repos", ".trash", "sample"), 0700))
	must(os.WriteFile(filepath.Join(old.root, "staging", "skip"), []byte("temporary"), 0600))
	target := filepath.Join(t.TempDir(), "new")
	if err = nasAction("import", target, old.root); err == nil {
		t.Fatal("migrated active service")
	}
	old.close()
	must(nasAction("import", target, old.root))
	must(nasAction("compare", target, old.root))
	must(nasAction("verify", target, ""))
	if _, err = os.Lstat(filepath.Join(target, "staging", "skip")); !os.IsNotExist(err) {
		t.Fatal("copied staging")
	}
	if _, err = os.Lstat(filepath.Join(target, "repos", ".trash", "sample")); err != nil {
		t.Fatal("trash missing")
	}
	if err = nasAction("import", target, old.root); err == nil {
		t.Fatal("replaced existing destination")
	}
	if err = nasAction("init", target, ""); err == nil {
		t.Fatal("reinitialized existing destination")
	}
	if err = checkFUSE(target); err == nil {
		t.Fatal("non-FUSE target accepted")
	}
	raw, err := os.ReadFile(filepath.Join(old.root, metadataFilename))
	must(err)
	modified := strings.Replace(string(raw), "test release", "fake release", 1)
	must(os.WriteFile(filepath.Join(target, metadataFilename), []byte(modified), 0600))
	if err = nasAction("compare", target, old.root); err == nil {
		t.Fatal("did not detect changed release")
	}
	restored, err := os.ReadFile(filepath.Join(old.root, metadataFilename))
	must(err)
	if string(restored) != string(raw) {
		t.Fatal("source changed")
	}
	must(os.WriteFile(filepath.Join(target, metadataFilename), raw, 0600))
	must(os.Symlink(filepath.Join(old.root, storeMarker), filepath.Join(old.root, "repos", "bad-link")))
	if err = nasAction("import", filepath.Join(t.TempDir(), "new"), old.root); err == nil {
		t.Fatal("followed symlink")
	}
}

func TestNASFailClosed(t *testing.T) {
	dir := t.TempDir()
	if err := nasAction("serve", filepath.Join(dir, "missing"), ""); err == nil {
		t.Fatal("accepted empty volume")
	}
	if err := checkAbsent(filepath.Join(dir, "missing")); err != nil {
		t.Fatal("unexpected new data store")
	}
	path := filepath.Join(dir, "gocryptfs.conf")
	const config = `{"Version":2,"EncryptedKey":"YWJj","FeatureFlags":["GCMIV128","DirIV","EMENames"]}`
	for _, bad := range []string{"{}", "corrupt", strings.Replace(config, "EMENames", "PlaintextNames", 1), strings.Replace(config, "GCMIV128", "unknown", 1)} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := validateCipherConfig(path); err == nil {
			t.Fatal("invalid encrypted configuration accepted")
		}
	}
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateCipherConfig(path); err != nil {
		t.Fatal(err)
	}
}
