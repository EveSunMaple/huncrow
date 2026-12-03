package colortheme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

// ErrRemoteTransfer reports a failed request or response read without exposing
// URLs or diagnostics supplied by remote servers and proxies.
var ErrRemoteTransfer = errors.New("theme download failed")

// FetchOptions overrides the HTTP client and registry endpoints for remote
// imports. Set fields before use and treat shared options as immutable.
type FetchOptions struct {
	Client          *http.Client // defaults to a client with a 30-second timeout
	OpenVSXBase     string       // defaults to https://open-vsx.org
	MarketplaceBase string       // defaults to https://marketplace.visualstudio.com
}

// FetchRemote downloads and normalizes a remote theme or extension pack into
// themesDir. A matching page slug moves its theme to the front of the results.
func FetchRemote(ctx context.Context, input, themesDir string, opts *FetchOptions) ([]Theme, error) {
	source, err := ParseSource(input)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options := FetchOptions{}
	if opts != nil {
		options = *opts
	}
	if options.Client == nil {
		options.Client = &http.Client{Timeout: 30 * time.Second}
	}
	fetch := themeDownload{client: options.Client}
	var themes []Theme
	if source.Kind == "direct" {
		themes, err = fetch.direct(ctx, source.DirectURL)
	} else {
		themes, err = fetch.registry(ctx, source, options)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return storeThemes(themesDir, prioritizeTheme(themes, source.ThemeSlug))
}

type themeDownload struct {
	client *http.Client
	origin *url.URL // restrict referenced files, including redirects, to this origin
}

func (fetch themeDownload) direct(ctx context.Context, source string) ([]Theme, error) {
	target, err := parseHTTPURL(source)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(path.Ext(target.Path), ".vsix") {
		return fetch.vsix(ctx, target)
	}
	data, final, err := fetch.read(ctx, target, maxThemeFileBytes)
	if err != nil {
		return nil, err
	}
	references := themeDownload{client: fetch.client, origin: final}
	reader := func(location, reference string) ([]byte, string, error) {
		return references.reference(ctx, location, reference)
	}
	name := strings.TrimSuffix(path.Base(target.Path), path.Ext(target.Path))
	theme, err := parseThemeData(data, final.String(), name, reader)
	if err != nil {
		return nil, err
	}
	return []Theme{theme}, nil
}

func (fetch themeDownload) reference(ctx context.Context, location, reference string) ([]byte, string, error) {
	ref, err := url.Parse(reference)
	if err != nil || ref.Scheme != "" || ref.Host != "" || ref.User != nil || strings.HasPrefix(reference, "//") || ref.Path == "" {
		return nil, "", fmt.Errorf("expected a relative theme URL")
	}
	base, err := parseHTTPURL(location)
	if err != nil {
		return nil, "", err
	}
	data, final, err := fetch.read(ctx, base.ResolveReference(ref), maxThemeFileBytes)
	if err != nil {
		return nil, "", err
	}
	return data, final.String(), nil
}

func (fetch themeDownload) registry(ctx context.Context, source SourceRef, opts FetchOptions) ([]Theme, error) {
	themes, err := fetch.openVSX(ctx, source, opts.OpenVSXBase)
	if err == nil {
		return themes, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	openVSXErr := fmt.Errorf("OpenVSX: %w", err)
	base, err := registryBase(opts.MarketplaceBase, marketplaceHost)
	if err == nil {
		target := base.JoinPath("_apis", "public", "gallery", "publishers", source.Publisher, "vsextensions", source.Extension, "latest", "vspackage")
		themes, err = fetch.vsix(ctx, target)
	}
	if err != nil {
		if canceled := ctx.Err(); canceled != nil {
			return nil, canceled
		}
		return nil, errors.Join(openVSXErr, fmt.Errorf("Marketplace: %w", err))
	}
	return themes, nil
}

func (fetch themeDownload) openVSX(ctx context.Context, source SourceRef, endpoint string) ([]Theme, error) {
	base, err := registryBase(endpoint, openVSXHost)
	if err != nil {
		return nil, err
	}
	data, final, err := fetch.read(ctx, base.JoinPath("api", source.Publisher, source.Extension), maxThemeFileBytes)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		Files struct{ Download string }
	}
	if err := json.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("parse extension metadata: %w", err)
	}
	download := strings.TrimSpace(metadata.Files.Download)
	if download == "" {
		return nil, fmt.Errorf("extension metadata has no files.download URL")
	}
	target, err := final.Parse(download)
	if err != nil {
		return nil, fmt.Errorf("invalid extension download URL")
	}
	if final.Scheme == "https" && target.Scheme == "http" {
		return nil, fmt.Errorf("extension download URL downgrades HTTPS to HTTP")
	}
	return fetch.vsix(ctx, target)
}

func registryBase(endpoint, host string) (*url.URL, error) {
	if endpoint == "" {
		endpoint = "https://" + host
	}
	base, err := parseHTTPURL(endpoint)
	if err != nil {
		return nil, err
	}
	if base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, fmt.Errorf("registry base URL must omit the query and fragment")
	}
	return base, nil
}

func (fetch themeDownload) vsix(ctx context.Context, target *url.URL) ([]Theme, error) {
	data, _, err := fetch.read(ctx, target, maxVSIXBytes)
	if err != nil {
		return nil, err
	}
	return ParseVSIX(data)
}

func (fetch themeDownload) read(ctx context.Context, target *url.URL, limit int64) ([]byte, *url.URL, error) {
	if err := fetch.validate(target); err != nil {
		return nil, nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, nil, themeTransferError(ctx, err)
	}
	client := *fetch.client
	final := request.URL
	var redirectErr error
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		redirectErr = fetch.checkRedirect(req, via)
		if redirectErr != nil {
			return redirectErr
		}
		final = req.URL
		return nil
	}
	response, err := client.Do(request)
	if err != nil {
		// The client wraps redirect failures with the remote Location value.
		if redirectErr != nil && ctx.Err() == nil {
			return nil, nil, redirectErr
		}
		return nil, nil, themeTransferError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	data, err := readThemePayload(response.Body, limit)
	if err != nil {
		if size, ok := errors.AsType[payloadTooLarge](err); ok {
			return nil, nil, size
		}
		return nil, nil, themeTransferError(ctx, err)
	}
	location := *final
	location.Fragment, location.RawFragment = "", ""
	return data, &location, nil
}

func (fetch themeDownload) checkRedirect(req *http.Request, via []*http.Request) error {
	if err := fetch.validate(req.URL); err != nil {
		return err
	}
	previous := via[len(via)-1].URL
	if previous.Scheme == "https" && req.URL.Scheme == "http" {
		return fmt.Errorf("theme download redirect downgrades HTTPS to HTTP")
	}
	if check := fetch.client.CheckRedirect; check != nil {
		err := check(req, via)
		if err == nil || err == http.ErrUseLastResponse {
			return err
		}
		return themeTransferError(req.Context(), err)
	}
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 theme download redirects")
	}
	return nil
}

func themeTransferError(ctx context.Context, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if failure, ok := errors.AsType[net.Error](err); ok && failure.Timeout() {
		return context.DeadlineExceeded
	}
	if failure, ok := errors.AsType[*netproxy.Error](err); ok {
		if failure.StatusCode != 0 {
			return fmt.Errorf("HTTP %d", failure.StatusCode)
		}
		switch failure.Kind {
		case netproxy.KindAuth, netproxy.KindConfig, netproxy.KindCredentialMissing, netproxy.KindCredentialUnavailable:
			return &netproxy.Error{Kind: failure.Kind}
		}
	}
	return ErrRemoteTransfer
}

func (fetch themeDownload) validate(target *url.URL) error {
	if err := validateHTTPURL(target); err != nil {
		return err
	}
	if fetch.origin != nil && !sameThemeOrigin(target, fetch.origin) {
		return fmt.Errorf("theme reference must stay on the same origin")
	}
	return nil
}

func sameThemeOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && themeURLPort(a) == themeURLPort(b)
}

func themeURLPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func prioritizeTheme(themes []Theme, slug string) []Theme {
	if slug == "" {
		return themes
	}
	slug = safeThemeSlug(slug)
	best, bestMatch, bestDifference := -1, 0, 0
	compactSlug := strings.ReplaceAll(slug, "-", "")
	for i, theme := range themes {
		name := safeThemeSlug(theme.Name)
		if name == slug {
			best = i
			break
		}
		compactName := strings.ReplaceAll(name, "-", "")
		var match, difference int
		switch {
		case strings.Contains(compactName, compactSlug):
			match, difference = 2, len(compactName)-len(compactSlug)
		case strings.Contains(compactSlug, compactName):
			match, difference = 1, len(compactSlug)-len(compactName)
		default:
			continue
		}
		if match > bestMatch || match == bestMatch && difference < bestDifference {
			best, bestMatch, bestDifference = i, match, difference
		}
	}
	if best <= 0 {
		return themes
	}
	return slices.Concat(themes[best:best+1], themes[:best], themes[best+1:])
}
