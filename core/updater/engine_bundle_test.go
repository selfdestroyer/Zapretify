package updater

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestEngineArchiveRejectsUntrustedBytes(t *testing.T) {
	if _, err := verifiedEngineArchive([]byte("untrusted archive")); err == nil {
		t.Fatal("expected SHA-256 verification before extracting the archive")
	}
}

func TestTrustedSetRejectsChangedLua(t *testing.T) {
	root := t.TempDir()
	lua := []byte("trusted lua")
	hashes := map[string]string{"lua/test.lua": fmt.Sprintf("%x", sha256.Sum256(lua))}
	if err := os.Mkdir(filepath.Join(root, "lua"), 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "lua", "test.lua")
	if err := os.WriteFile(path, lua, 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyEngineFiles(root, hashes); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed lua"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyEngineFiles(root, hashes); err == nil {
		t.Fatal("accepted a modified Lua script")
	}
}

func TestEngineArchiveRejectsUnexpectedPayload(t *testing.T) {
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	file, err := w.Create(engineArchivePrefix + "lua/unexpected.lua")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("untrusted")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if err := unpackEngineFiles(r, t.TempDir(), nil); err == nil {
		t.Fatal("unexpected file was accepted")
	}
}

func TestEngineReplacementRestoresOldFilesIfStartFails(t *testing.T) {
	root := t.TempDir()
	active, candidate := filepath.Join(root, "current"), filepath.Join(root, "candidate")
	for _, dir := range []string{active, candidate} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "marker"), []byte(filepath.Base(dir)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	err := switchEngineBundle(active, candidate, func() error { return errors.New("startup failed") })
	if err == nil {
		t.Fatal("start failure was lost")
	}
	data, err := os.ReadFile(filepath.Join(active, "marker"))
	if err != nil || string(data) != "current" {
		t.Fatalf("previous files were not restored: %q, %v", data, err)
	}
}
