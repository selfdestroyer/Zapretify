package updater

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// These are the Windows x64 artifact names used by build_all.bat and historical releases.
var (
	windowsSetupName    = regexp.MustCompile(`^zapretify-setup-v([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})\.exe$`)
	windowsPortableName = regexp.MustCompile(`^zapretify-portable-v([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})\.zip$`)
)

func checkWindowsUpdate(ctx context.Context, client *http.Client, endpoint, repo, current string) (*UpdateCheckResult, error) {
	releasePage := fmt.Sprintf("https://github.com/%s/releases", repo)
	best := &UpdateCheckResult{
		CurrentVersion: current,
		LatestVersion:  current,
		ReleaseURL:     releasePage,
	}
	bestIsSetup := false
	for page := 1; ; page++ {
		var releases []GithubRelease
		next, err := fetchGitHubReleaseJSON(ctx, client, fmt.Sprintf("%s?per_page=100&page=%d", endpoint, page), &releases)
		if err != nil {
			return nil, err
		}
		for _, release := range releases {
			if release.Draft || release.Prerelease {
				continue
			}
			for _, asset := range release.Assets {
				if asset.BrowserDownloadURL == "" {
					continue
				}
				version, setup := windowsAssetVersion(asset.Name)
				if version == "" {
					continue
				}
				newer := isVersionNewer(version, best.LatestVersion)
				sameVersion := !newer && !isVersionNewer(best.LatestVersion, version)
				preferSetup := sameVersion && setup && !bestIsSetup
				if !newer && !(preferSetup || (sameVersion && best.Release == nil)) {
					continue
				}
				link := release.HTMLURL
				if link == "" {
					link = releasePage
				}
				// Compare the installer version so a combined release can contain builds
				// for Windows and macOS with different versions.
				bestIsSetup = setup
				best = &UpdateCheckResult{
					Available:      isVersionNewer(version, current),
					CurrentVersion: current,
					LatestVersion:  version,
					ReleaseNotes:   release.Body,
					DownloadURL:    asset.BrowserDownloadURL,
					ReleaseURL:     link,
					AssetSize:      asset.Size,
					Release:        &release,
				}
			}
		}
		if !next || len(releases) == 0 {
			return best, nil
		}
	}
}

func windowsAssetVersion(name string) (version string, setup bool) {
	name = strings.ToLower(name)
	if m := windowsSetupName.FindStringSubmatch(name); m != nil {
		return m[1], true
	}
	if m := windowsPortableName.FindStringSubmatch(name); m != nil {
		return m[1], false
	}
	return "", false
}
