// Package appupdate serves application update files through the editor's proxy settings.
package appupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

var (
	updateTarget = regexp.MustCompile(`^[a-z0-9]+-[a-z0-9]+$`)
	githubRepo   = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)
)

// Source is safe for concurrent use. It keeps the proxy settings it was
// created with so an update can download its files after settings change.
type Source struct {
	manifestURL  string
	proxy        netproxy.Snapshot
	base         *http.Client
	stallTimeout time.Duration
	retries      [2]time.Duration
}

// NewSource derives the stable manifest location from the embedded MyGo
// release configuration. Proxy settings and credentials are used on request.
func NewSource(appConfig []byte, target string, proxy netproxy.Snapshot) (*Source, error) {
	manifest, err := manifestLocation(appConfig, target)
	if err != nil {
		return nil, err
	}
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("updates need a standard HTTP transport")
	}
	baseline := transport.Clone()
	baseline.ResponseHeaderTimeout = 30 * time.Second
	return newSource(manifest, proxy, baseline), nil
}

func newSource(manifest string, proxy netproxy.Snapshot, transport *http.Transport) *Source {
	return &Source{
		manifestURL:  manifest,
		proxy:        proxy,
		base:         &http.Client{Transport: transport, CheckRedirect: checkRedirect},
		stallTimeout: time.Minute,
		retries:      [2]time.Duration{time.Second, 3 * time.Second},
	}
}

func manifestLocation(appConfig []byte, target string) (string, error) {
	if !updateTarget.MatchString(target) {
		return "", errors.New("updates need a platform target in goos-goarch format")
	}
	var config struct {
		Updates struct {
			GitHub    string `json:"github"`
			TagPrefix string `json:"tagPrefix"`
			URL       string `json:"url"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(appConfig, &config); err != nil {
		return "", errors.New("invalid update configuration")
	}
	settings := config.Updates
	if settings.TagPrefix != "" && settings.TagPrefix != "v" {
		return "", errors.New("custom update tag prefixes are unsupported")
	}
	if (settings.GitHub == "") == (settings.URL == "") {
		return "", errors.New("updates need either a GitHub repository or a directory URL")
	}
	name := "update-" + target + ".json"
	if settings.URL != "" {
		directory, err := url.Parse(settings.URL)
		if err != nil || !secureURL(directory) || strings.ContainsAny(settings.URL, "?#") {
			return "", errors.New("updates need an HTTPS directory URL without credentials, query or fragment")
		}
		return strings.TrimSuffix(settings.URL, "/") + "/" + name, nil
	}
	_, repo, _ := strings.Cut(settings.GitHub, "/")
	if !githubRepo.MatchString(settings.GitHub) || repo == "." || repo == ".." {
		return "", errors.New("updates need a GitHub repository in owner/name format")
	}
	return "https://github.com/" + settings.GitHub + "/releases/latest/download/" + name, nil
}

func secureURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if !secureURL(req.URL) {
		return ErrHTTPS
	}
	if len(via) >= 10 {
		return ErrRedirects
	}
	return nil
}

// Manifest opens the stable platform manifest. The caller must close it.
func (s *Source) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	if prereleases {
		return nil, ErrPrereleases
	}
	return s.Open(ctx, s.manifestURL)
}
