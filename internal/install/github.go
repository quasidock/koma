package install

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultGitHubAPIBase = "https://api.github.com"

// GitHubRelease models the subset of the GitHub Releases API payload koma needs.
type GitHubRelease struct {
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Assets  []GitHubAsset `json:"assets"`
}

// GitHubAsset represents a downloadable file attached to a release.
type GitHubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// GitHubClient fetches release metadata and assets from GitHub.
type GitHubClient struct {
	BaseURL    string
	HTTPClient *http.Client
	Token      string
	UserAgent  string
}

// NewGitHubClient creates a client configured with optional GITHUB_TOKEN/GH_TOKEN.
func NewGitHubClient() *GitHubClient {
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	return &GitHubClient{
		BaseURL:    DefaultGitHubAPIBase,
		HTTPClient: &http.Client{Timeout: 5 * time.Minute},
		Token:      token,
		UserAgent:  "koma-installer/1.0",
	}
}

// GetRelease fetches either the latest release (tag == "" or "latest") or a specific tag.
func (c *GitHubClient) GetRelease(ctx context.Context, owner, repo, tag string) (*GitHubRelease, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultGitHubAPIBase
	}

	var endpoint string
	tag = strings.TrimSpace(tag)
	if tag == "" || strings.EqualFold(tag, "latest") {
		endpoint = fmt.Sprintf("%s/repos/%s/%s/releases/latest", base, owner, repo)
	} else {
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		endpoint = fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", base, owner, repo, tag)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req, true)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch release %s/%s (%s): %w", owner, repo, endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub API returned %d for %s/%s: %s", resp.StatusCode, owner, repo, strings.TrimSpace(string(body)))
	}

	var rel GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode release JSON for %s/%s: %w", owner, repo, err)
	}
	return &rel, nil
}

// DownloadBytes fetches small text payloads (such as SHA256SUMS files).
func (c *GitHubClient) DownloadBytes(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req, false)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

// DownloadToFile streams url to dstPath.
func (c *GitHubClient) DownloadToFile(ctx context.Context, url, dstPath string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	c.applyHeaders(req, false)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}

	f, err := os.Create(dstPath)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return n, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return n, closeErr
	}
	return n, nil
}

func (c *GitHubClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *GitHubClient) applyHeaders(req *http.Request, isAPI bool) {
	ua := c.UserAgent
	if ua == "" {
		ua = "koma-installer/1.0"
	}
	req.Header.Set("User-Agent", ua)
	if isAPI {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
}
