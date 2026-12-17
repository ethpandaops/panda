package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/ethpandaops/panda/internal/githubapi"
	"github.com/ethpandaops/panda/internal/version"
)

const (
	RepoOwner = "ethpandaops"

	RepoName = "panda"

	apiTimeout = 10 * time.Second
)

type Release struct {
	TagName    string  `json:"tag_name"`
	HTMLURL    string  `json:"html_url"`
	Prerelease bool    `json:"prerelease"`
	Draft      bool    `json:"draft"`
	Assets     []Asset `json:"assets"`
}

type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type ReleaseChecker struct {
	owner      string
	repo       string
	httpClient *http.Client
}

func NewReleaseChecker(owner, repo string) *ReleaseChecker {
	return &ReleaseChecker{
		owner: owner,
		repo:  repo,
		httpClient: &http.Client{
			Timeout:   apiTimeout,
			Transport: &version.Transport{},
		},
	}
}

func (r *ReleaseChecker) LatestRelease(ctx context.Context) (*Release, error) {
	url := fmt.Sprintf(
		"https://api.github.com/repos/%s/%s/releases/latest",
		r.owner, r.repo,
	)

	var release Release
	if err := r.getJSON(ctx, url, &release); err != nil {
		return nil, err
	}

	if !release.AssetsReady() {
		return nil, release.assetsPendingError()
	}

	return &release, nil
}

// LatestReleaseIncludingPrereleases fetches the most recently published
// release, pre-releases included. GitHub's /releases/latest endpoint never
// returns pre-releases, so this lists releases (newest first) and takes the
// first published one.
func (r *ReleaseChecker) LatestReleaseIncludingPrereleases(ctx context.Context) (*Release, error) {
	url := fmt.Sprintf(
		"https://api.github.com/repos/%s/%s/releases?per_page=20",
		r.owner, r.repo,
	)

	var releases []Release
	if err := r.getJSON(ctx, url, &releases); err != nil {
		return nil, err
	}

	release := firstPublished(releases)
	if release == nil {
		return nil, fmt.Errorf("no published releases found for %s/%s", r.owner, r.repo)
	}

	if !release.AssetsReady() {
		return nil, release.assetsPendingError()
	}

	return release, nil
}

func (r *Release) FindAsset(goos, goarch, binaryName string) (*Asset, error) {
	version := strings.TrimPrefix(r.TagName, "v")
	name := fmt.Sprintf("%s_%s_%s_%s.tar.gz", binaryName, version, goos, goarch)

	for i := range r.Assets {
		if r.Assets[i].Name == name {
			return &r.Assets[i], nil
		}
	}

	return nil, fmt.Errorf(
		"no asset found for %s/%s (expected %s)",
		goos, goarch, name,
	)
}

func (r *Release) FindCurrentPlatformAsset() (*Asset, error) {
	return r.FindAsset(runtime.GOOS, runtime.GOARCH, RepoName)
}

func (r *Release) AssetsReady() bool {
	if _, err := r.FindCurrentPlatformAsset(); err != nil {
		return false
	}

	if _, err := r.ChecksumsAsset(); err != nil {
		return false
	}

	return true
}

func (r *Release) ChecksumsAsset() (*Asset, error) {
	for i := range r.Assets {
		if r.Assets[i].Name == "checksums.txt" {
			return &r.Assets[i], nil
		}
	}

	return nil, fmt.Errorf("no checksums.txt asset found in release %s", r.TagName)
}

func (r *Release) assetsPendingError() error {
	return fmt.Errorf(
		"release %s is published but its %s/%s assets are not available yet "+
			"(they may still be uploading); try again shortly",
		r.TagName, runtime.GOOS, runtime.GOARCH,
	)
}

func (r *ReleaseChecker) getJSON(ctx context.Context, url string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github+json")

	if token := githubapi.Token(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching release info: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github API returned %d", resp.StatusCode)
	}

	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return fmt.Errorf("decoding release info: %w", err)
	}

	return nil
}

func firstPublished(releases []Release) *Release {
	for i := range releases {
		if !releases[i].Draft {
			return &releases[i]
		}
	}

	return nil
}
