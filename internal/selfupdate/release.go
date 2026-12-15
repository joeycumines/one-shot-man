package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// DefaultAPIBase is the GitHub REST API root.
const DefaultAPIBase = "https://api.github.com"

// DefaultRepo is the repository whose releases carry osm binaries.
const DefaultRepo = "joeycumines/one-shot-man"

// maxMetadataBytes bounds the release metadata response body.
const maxMetadataBytes = 4 << 20

var (
	// ErrNoRelease reports that the repository has no published release.
	ErrNoRelease = errors.New("no published release found")
	// ErrRateLimited reports that GitHub refused the request for rate limiting.
	ErrRateLimited = errors.New("GitHub API rate limit exceeded")
	// ErrAssetMissing reports that a release lacks a required asset.
	ErrAssetMissing = errors.New("release asset missing")
)

// tagPattern restricts tags to characters that are safe inside asset and
// file names.
var tagPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// Release is a published GitHub release.
type Release struct {
	Tag    string
	Assets []Asset
}

// Asset is a file attached to a release.
type Asset struct {
	Name string
	URL  string
	Size int64
}

// Asset returns the release asset called name.
func (r Release) Asset(name string) (Asset, error) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("%w: release %s has no %s", ErrAssetMissing, r.Tag, name)
}

// Source fetches release metadata and assets from GitHub.
type Source struct {
	// HTTP performs every request.
	HTTP *http.Client
	// APIBase is the REST API root, such as DefaultAPIBase.
	APIBase string
	// Repo is the owner/name repository.
	Repo string
	// Token, when set, authenticates the metadata request only. It lifts
	// the unauthenticated rate limit shared by every host behind one IP.
	Token string
	// UserAgent identifies the client, as GitHub requires.
	UserAgent string
}

type releaseResponse struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

// Latest returns the newest published release. GitHub excludes drafts and
// prereleases from this endpoint.
func (s Source) Latest(ctx context.Context) (Release, error) {
	endpoint := strings.TrimRight(s.APIBase, "/") + "/repos/" + s.Repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", s.UserAgent)
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("query latest release: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return Release{}, fmt.Errorf("read latest release: %w", err)
	}
	if len(body) > maxMetadataBytes {
		return Release{}, fmt.Errorf("latest release metadata exceeds %d bytes", maxMetadataBytes)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return Release{}, fmt.Errorf("%w in %s", ErrNoRelease, s.Repo)
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		return Release{}, fmt.Errorf("%w; set GH_TOKEN or GITHUB_TOKEN to authenticate, or retry after %s", ErrRateLimited, rateLimitReset(resp))
	default:
		return Release{}, fmt.Errorf("query latest release: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var decoded releaseResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return Release{}, fmt.Errorf("decode latest release: %w", err)
	}
	if !tagPattern.MatchString(decoded.TagName) {
		return Release{}, fmt.Errorf("latest release has an unusable tag %q", decoded.TagName)
	}
	rel := Release{Tag: decoded.TagName, Assets: make([]Asset, 0, len(decoded.Assets))}
	for _, a := range decoded.Assets {
		rel.Assets = append(rel.Assets, Asset{Name: a.Name, URL: a.BrowserDownloadURL, Size: a.Size})
	}
	return rel, nil
}

// rateLimitReset describes when the rate limit window reopens.
func rateLimitReset(resp *http.Response) string {
	if v := resp.Header.Get("Retry-After"); v != "" {
		return v + " seconds"
	}
	if v := resp.Header.Get("X-RateLimit-Reset"); v != "" {
		return "the reset at unix time " + v
	}
	return "the rate limit window resets"
}

// checkDownloadURL rejects asset URLs that are not absolute HTTPS URLs.
func checkDownloadURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse asset URL %q: %w", raw, err)
	}
	if u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("asset URL %q is not an absolute https URL", raw)
	}
	return nil
}
