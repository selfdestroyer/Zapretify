package updater

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPickAsset(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "SHA256SUMS.txt"},
		{Name: "Zapretify-macOS-v1.5.0.zip"},
		{Name: "Zapretify-macOS-v1.5.0.dmg"},
		{Name: "Zapretify-Setup-v1.5.0.exe"},
		{Name: "Zapretify-Portable-v1.5.0.zip"},
	}
	if a := pickAsset(assets, "darwin"); a == nil || a.Name != "Zapretify-macOS-v1.5.0.dmg" {
		t.Fatalf("darwin: %+v", a)
	}
	if a := pickAsset(assets, "windows"); a == nil || a.Name != "Zapretify-Setup-v1.5.0.exe" {
		t.Fatalf("windows: %+v", a)
	}
	// A Windows-only release (1.4.x) has nothing for macOS: the UI opens the release page.
	if a := pickAsset(assets[3:], "darwin"); a != nil {
		t.Fatalf("darwin without dmg: %+v", a)
	}
}

func TestMacUpdateFindsCompatibleReleaseBelowWindowsLatest(t *testing.T) {
	asset := func(name string) ReleaseAsset {
		return ReleaseAsset{Name: name, BrowserDownloadURL: "https://github.com/download/" + name}
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var releases []GithubRelease
		switch r.URL.Query().Get("page") {
		case "1":
			w.Header().Set("Link", `<https://api.github.com/releases?page=2>; rel="next"`)
			releases = []GithubRelease{
				{TagName: "v2.1.7", Assets: []ReleaseAsset{asset("Zapretify-Setup-v2.1.7.exe"), asset("other.dmg")}},
				{TagName: "v1.9.0", Prerelease: true, Assets: []ReleaseAsset{asset("Zapretify-macOS-v1.9.0.dmg")}},
				{TagName: "v1.8.0", Draft: true, Assets: []ReleaseAsset{asset("Zapretify-macOS-v1.8.0.dmg")}},
			}
		case "2":
			releases = []GithubRelease{
				{TagName: "v2.0.0", Assets: []ReleaseAsset{asset("Zapretify-macOS-v1.5.2.dmg"), asset("Zapretify-macOS-v1.5.2-arm64.dmg")}},
				{TagName: "v1.5.3", Assets: []ReleaseAsset{asset("Zapretify-macOS-v1.5.3-x86_64.dmg")}},
				{TagName: "v1.5.1", Assets: []ReleaseAsset{asset("Zapretify-macOS-v1.5.1.dmg")}},
			}
		default:
			http.Error(w, "unexpected page", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(releases)
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	for _, test := range []struct {
		arch, installed, latest, filename string
		available                         bool
	}{
		{"arm64", "1.5.1", "1.5.2", "Zapretify-macOS-v1.5.2-arm64.dmg", true},
		{"arm64", "1.5.2", "1.5.2", "Zapretify-macOS-v1.5.2-arm64.dmg", false},
		{"amd64", "1.5.1", "1.5.3", "Zapretify-macOS-v1.5.3-x86_64.dmg", true},
		{"amd64", "1.6.0", "1.6.0", "", false},
	} {
		got, err := checkMacUpdate(t.Context(), srv.Client(), srv.URL, "selfdestroyer/Zapretify", test.installed, test.arch)
		if err != nil {
			t.Fatal(err)
		}
		var expectedURL string
		if test.filename != "" {
			expectedURL = asset(test.filename).BrowserDownloadURL
		}
		if got.Available != test.available || got.LatestVersion != test.latest || got.DownloadURL != expectedURL {
			t.Errorf("%+v: unexpected result %+v", test, got)
		}
	}
}
