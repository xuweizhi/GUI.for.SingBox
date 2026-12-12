package bridge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const maxReleaseSize = 128 << 20
const maxCoreSize = 256 << 20

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)
var shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type coreRelease struct {
	Version  string `json:"version"`
	SHA      string `json:"sha"`
	Name     string `json:"name"`
	Uploader string `json:"uploader"`
}
type releaseMetadata struct {
	Tag        string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
	Assets     []struct {
		Name     string
		Digest   string
		Uploader struct{ Login string }
	}
}

func validBranch(b string) bool { return b == "main" || b == "alpha" }
func releaseName(v string) string {
	return "sing-box-" + v + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
}
func chooseRelease(branch string, list []releaseMetadata) (coreRelease, error) {
	for _, m := range list {
		if m.Draft || m.Prerelease != (branch == "alpha") || !strings.HasPrefix(m.Tag, "v") {
			continue
		}
		v := strings.TrimPrefix(m.Tag, "v")
		if !versionPattern.MatchString(v) {
			continue
		}
		for _, asset := range m.Assets {
			if asset.Name != releaseName(v) {
				continue
			}
			sha, ok := strings.CutPrefix(asset.Digest, "sha256:")
			if !ok || !shaPattern.MatchString(sha) {
				return coreRelease{}, errors.New("digest")
			}
			return coreRelease{v, sha, asset.Name, asset.Uploader.Login}, nil
		}
		break
	}
	return coreRelease{}, errors.New("asset")
}

// API credentials never travel to a release host or mirror. Trust only the
// digest independently read from GitHub, including when a mirror is enabled.
func releaseBytes(ctx context.Context, address, proxy string, api bool, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil {
		return nil, errors.New("source")
	}
	client := &http.Client{Timeout: 3 * time.Minute, Transport: requestTransport(RequestOptions{Proxy: proxy})}
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		host := r.URL.Hostname()
		if api || len(via) > 5 || r.URL.Scheme != "https" || r.URL.User != nil || (host != req.URL.Hostname() && host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	if api {
		if req.URL.Host != "api.github.com" {
			return nil, errors.New("source")
		}
		client.Timeout = 25 * time.Second
		if token := currentConfig().GithubToken; token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("download")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > limit {
		return nil, errors.New("download")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New("download")
	}
	return raw, nil
}
func latestRelease(ctx context.Context, branch, proxy string) (coreRelease, error) {
	if !validBranch(branch) || runtime.GOOS != "linux" {
		return coreRelease{}, errors.New("platform")
	}
	address := "https://api.github.com/repos/SagerNet/sing-box/releases"
	if branch == "alpha" {
		address += "?per_page=3"
	} else {
		address += "/latest"
	}
	raw, err := releaseBytes(ctx, address, proxy, true, 12<<20)
	if err != nil {
		return coreRelease{}, err
	}
	if branch == "main" {
		raw = append(append([]byte{'['}, raw...), ']')
	}
	var releases []releaseMetadata
	if json.Unmarshal(raw, &releases) != nil {
		return coreRelease{}, errors.New("asset")
	}
	return chooseRelease(branch, releases)
}

func getCoreArchive(ctx context.Context, req upgradeRequest) ([]byte, error) {
	release, err := latestRelease(ctx, req.Branch, req.Proxy)
	if err != nil {
		return nil, err
	}
	if release != req.Release {
		return nil, errors.New("stale")
	}
	if release.Uploader != "github-actions[bot]" && !req.Confirmed {
		return nil, errors.New("uploader")
	}
	address := "https://github.com/SagerNet/sing-box/releases/download/v" + release.Version + "/" + release.Name
	cfg := currentConfig()
	if mirror := cfg.GithubMirror; cfg.GithubAcceleration && mirror != "" {
		if strings.Contains(mirror, "{url}") {
			address = strings.ReplaceAll(mirror, "{url}", address)
		} else {
			address = strings.TrimRight(mirror, "/") + "/" + address
		}
		u, err := url.Parse(address)
		if err != nil || u.Host == "" || u.Scheme != "https" || u.User != nil {
			return nil, errors.New("mirror")
		}
	}
	raw, err := releaseBytes(ctx, address, req.Proxy, false, maxReleaseSize)
	if err != nil {
		return nil, err
	}
	return unpackCore(ctx, raw, release)
}

func unpackCore(ctx context.Context, raw []byte, release coreRelease) ([]byte, error) {
	if digestBytes(raw) != release.SHA {
		return nil, errors.New("digest")
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("archive")
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: gz, N: maxCoreSize + 16<<20}
	tr := tar.NewReader(limited)
	var binary []byte
	for count := 0; ; count++ {
		if ctx.Err() != nil {
			return nil, errors.New("cancelled")
		}
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || count >= 100 || header.Size > maxCoreSize || strings.HasPrefix(header.Name, "/") || strings.Contains(header.Name, "..") || strings.Contains(header.Name, "\\") {
			return nil, errors.New("archive")
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return nil, errors.New("archive")
		}
		if path.Base(header.Name) != "sing-box" {
			continue
		}
		if binary != nil || header.Size <= 0 || header.Name != strings.TrimSuffix(release.Name, ".tar.gz")+"/sing-box" {
			return nil, errors.New("archive")
		}
		binary, err = io.ReadAll(tr)
		if err != nil {
			return nil, errors.New("archive")
		}
	}
	if _, err = io.Copy(io.Discard, limited); err != nil || limited.N == 0 || len(binary) == 0 {
		return nil, errors.New("archive")
	}
	return binary, nil
}
