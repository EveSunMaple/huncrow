package lspinstall

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"golang.org/x/net/http/httpproxy"
)

func (in *Installer) installArchive(ctx context.Context, entry asset, path string, opts InstallOptions) error {
	client := in.client
	if opts.Proxy != nil {
		var err error
		client, err = opts.Proxy.Client(ctx, client)
		if err != nil {
			return err
		}
		defer client.CloseIdleConnections()
	}
	return in.archive(ctx, client, entry, path, opts.Progress)
}

func (opts InstallOptions) childEnv(ctx context.Context, base []string) ([]string, error) {
	if opts.Proxy == nil {
		return base, nil
	}
	return opts.Proxy.ChildEnv(ctx, base, netproxy.Tool)
}

func (opts InstallOptions) npmEnv(ctx context.Context, base []string, staging string) ([]string, error) {
	env, err := opts.childEnv(ctx, base)
	if err != nil || opts.Proxy == nil || opts.Proxy.Config.Mode == settings.ProxyModeSystem {
		return env, err
	}

	proxy, noProxy := "false", "*" // npm ignores an empty env override.
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "https_proxy":
			proxy = value
		case "no_proxy":
			noProxy = value
		}
	}
	// npm's agent does exact domain matching and does not interpret * as
	// a wildcard. Disable its proxy entirely for the app's bypass-all rule.
	bypassAll := noProxy == "*"
	httpsProxy := proxy
	if bypassAll {
		proxy, httpsProxy = "false", "null"
	}
	overrides := []string{
		"npm_config_proxy=" + proxy,
		"npm_config_https_proxy=" + httpsProxy,
		"npm_config_noproxy=" + noProxy,
	}
	isolateLogs := opts.Proxy.Config.Auth
	if isolateLogs {
		// Older npm versions use <cache>/_logs regardless of logs-dir.
		// npm can clean logs even when logs-max is zero, so isolate both
		// paths outside the content that gets published after installation.
		overrides = append(overrides,
			"npm_config_cache="+filepath.Join(filepath.Dir(staging), "npm-cache"),
			"npm_config_logs_dir="+filepath.Join(filepath.Dir(staging), "npm-logs"),
			"npm_config_logs_max=0", "npm_config_timing=false")
	}
	result := make([]string, 0, len(env)+len(overrides))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if npmEnvOverride(key, isolateLogs, bypassAll) {
			continue
		}
		result = append(result, entry)
	}
	return append(result, overrides...), nil
}

func npmEnvOverride(key string, isolateLogs, bypassAll bool) bool {
	lower := strings.ToLower(key)
	switch strings.ReplaceAll(lower, "-", "_") {
	case "npm_config_proxy", "npm_config_https_proxy", "npm_config_noproxy", "proxy":
		return true
	case "npm_config_cache", "npm_config_logs_dir", "npm_config_logs_max", "npm_config_timing":
		return isolateLogs
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
		// npm also reads mixed-case variants left behind by ChildEnv on Unix.
		return bypassAll || key != lower && key != strings.ToUpper(lower)
	}
	return false
}

func newHTTPClient(env []string) *http.Client {
	var config httpproxy.Config
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(name) {
		case "http_proxy":
			config.HTTPProxy = value
		case "https_proxy":
			config.HTTPSProxy = value
		case "no_proxy":
			config.NoProxy = value
		}
	}
	proxy := config.ProxyFunc()
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) { return proxy(req.URL) },
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:   true,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{Transport: transport}
}
