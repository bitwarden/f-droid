// Package ghcli is a thin wrapper around the authenticated `gh` CLI.
package ghcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type ReleaseAsset struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type Release struct {
	TagName    string         `json:"tag_name"`
	Name       string         `json:"name"`
	Body       string         `json:"body"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	HTMLURL    string         `json:"html_url"`
	Assets     []ReleaseAsset `json:"assets"`
}

type RepoInfo struct {
	Description string
	License     string // SPDX ID, empty if unknown
}

var validPathPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// repoPath builds the REST path for a repository. Owner and name end up in a gh
// argument, so anything that could alter the endpoint (e.g. "?", "/", "..") is rejected.
func repoPath(owner, name string) (string, error) {
	for _, part := range []string{owner, name} {
		if !validPathPart.MatchString(part) || part == "." || part == ".." {
			return "", fmt.Errorf("invalid GitHub repository %q/%q", owner, name)
		}
	}
	return "repos/" + owner + "/" + name, nil
}

const downloadTimeout = 5 * time.Minute

// stream executes gh, streaming its stdout to w. Replaced in tests.
var stream = runGh

// run runs gh and returns its stdout.
func run(args ...string) ([]byte, error) {
	var stdout bytes.Buffer
	err := stream(context.Background(), &stdout, args...)
	return stdout.Bytes(), err
}

// runGh executes gh, streaming its stdout to w. The error includes gh's stderr.
func runGh(ctx context.Context, w io.Writer, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Stdout = w
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func GetRepo(owner, name string) (RepoInfo, error) {
	path, err := repoPath(owner, name)
	if err != nil {
		return RepoInfo{}, err
	}
	out, err := run("api", path)
	if err != nil {
		return RepoInfo{}, err
	}
	var r struct {
		Description string `json:"description"`
		License     *struct {
			SPDXID string `json:"spdx_id"`
		} `json:"license"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return RepoInfo{}, fmt.Errorf("parsing repo response: %w", err)
	}
	info := RepoInfo{Description: r.Description}
	if r.License != nil {
		info.License = r.License.SPDXID
	}
	return info, nil
}

func ListReleases(owner, name string) ([]Release, error) {
	path, err := repoPath(owner, name)
	if err != nil {
		return nil, err
	}
	out, err := run("api", "--paginate", "--slurp", path+"/releases?per_page=100")
	if err != nil {
		return nil, err
	}
	var pages [][]Release
	if err := json.Unmarshal(out, &pages); err != nil {
		return nil, fmt.Errorf("parsing releases response: %w", err)
	}
	var all []Release
	for _, p := range pages {
		all = append(all, p...)
	}
	return all, nil
}

// DownloadAsset streams a release asset to w, giving up after downloadTimeout.
func DownloadAsset(owner, name string, assetID int64, w io.Writer) error {
	path, err := repoPath(owner, name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()
	return stream(ctx, w, "api", "-H", "Accept: application/octet-stream",
		fmt.Sprintf("%s/releases/assets/%d", path, assetID))
}
