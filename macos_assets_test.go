package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMacAssetCatalogCompatibility(t *testing.T) {
	if err := validateMacAssetCatalog("."); err != nil {
		t.Fatalf("bundled catalog: %v", err)
	}
	staging := t.TempDir()
	path := filepath.Join(staging, "strategies.json")
	if err := os.WriteFile(path, []byte(`{"strategies":[{"id":"invalid","raw_args":"--wf-unknown"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateMacAssetCatalog(staging); err == nil {
		t.Fatal("incompatible catalog passed validation")
	}
}
