package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompatibleAssetsStagesFailuresAndKeepsUserFiles(t *testing.T) {
	root := t.TempDir()
	lists := filepath.Join(root, "lists")
	managed := filepath.Join(lists, "list-general.txt")
	user := filepath.Join(lists, "list-general-user.txt")
	writeTestFile(t, managed, "old.example\n")
	writeTestFile(t, user, "user.example\n")

	change := func(failed bool) func(string, string) (*AssetUpdateSummary, error) {
		return func(stageLists, stageRoot string) (*AssetUpdateSummary, error) {
			if _, err := os.Stat(filepath.Join(stageLists, "list-general-user.txt")); !os.IsNotExist(err) {
				t.Fatal("user list entered update staging")
			}
			writeTestFile(t, filepath.Join(stageLists, "list-general.txt"), "new.example\n")
			writeTestFile(t, filepath.Join(stageRoot, "bin", "new.bin"), "payload")
			summary := &AssetUpdateSummary{UpdatedFiles: []string{"list-general.txt", "bin/new.bin"}, Changed: true}
			if failed {
				summary.FailedFiles = []string{"general.bat"}
			}
			return summary, nil
		}
	}
	if _, err := updateCompatibleAssets(lists, root, change(true)); err == nil {
		t.Fatal("partially downloaded assets were accepted")
	}
	if got := readTestFile(t, managed); got != "old.example\n" {
		t.Fatalf("partial update changed live list: %q", got)
	}
	if _, err := updateCompatibleAssets(lists, root, change(false)); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, managed); got != "new.example\n" {
		t.Fatalf("valid list was not installed: %q", got)
	}
	if _, err := RestoreAssetsBackup(lists, root); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, managed); got != "old.example\n" || readTestFile(t, user) != "user.example\n" {
		t.Fatal("rollback failed or changed user data")
	}
}
