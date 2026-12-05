package updater

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// The unqualified image name is the existing universal macOS distribution.
var macImageName = regexp.MustCompile(`^zapretify-macos-v([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})(?:-(universal|arm64|amd64|x86_64|x64))?\.dmg$`)

func checkMacUpdate(ctx context.Context, client *http.Client, endpoint, repo, current, arch string) (*UpdateCheckResult, error) {
	releasePage := fmt.Sprintf("https://github.com/%s/releases", repo)
	best := &UpdateCheckResult{
		CurrentVersion: current,
		LatestVersion:  current,
		ReleaseURL:     releasePage,
	}
	bestNative := false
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
				version, native := macAssetVersion(asset.Name, arch)
				if version == "" || asset.BrowserDownloadURL == "" {
					continue
				}
				newer := isVersionNewer(version, best.LatestVersion)
				sameVersion := !newer && !isVersionNewer(best.LatestVersion, version)
				if !newer && !(sameVersion && (best.Release == nil || (native && !bestNative))) {
					continue
				}
				link := release.HTMLURL
				if link == "" {
					link = releasePage
				}
				bestNative = native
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

func macAssetVersion(name, arch string) (version string, native bool) {
	match := macImageName.FindStringSubmatch(strings.ToLower(name))
	if match == nil {
		return "", false
	}
	switch match[2] {
	case "", "universal":
		return match[1], false
	case arch:
		return match[1], true
	case "x86_64", "x64":
		if arch == "amd64" {
			return match[1], true
		}
	}
	return "", false
}
