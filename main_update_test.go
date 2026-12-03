package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"

	"github.com/Licoy/huncrow/internal/app"
	"github.com/Licoy/huncrow/internal/appupdate"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/locales"
)

func TestUpdateSourceInitializationFailure(t *testing.T) {
	for _, tc := range []struct{ name, dataDir string }{
		{"missing data directory", ""},
		{"invalid data directory", filepath.Join(t.TempDir(), "\x00")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy, proxyErr := configureProxy(tc.dataDir)
			if proxy != nil || proxyErr == nil {
				t.Fatal("expected a proxy initialization failure")
			}
			var source mygo.UpdateSource
			stop := configureUpdateSource(proxy, proxyErr, func(published mygo.UpdateSource) { source = published })
			if stop != nil || source == nil {
				t.Fatal("initialization failure did not publish a failing source")
			}
			body, err := source.Manifest(t.Context(), false)
			if body != nil || !errors.Is(err, proxyErr) || err.Error() != locales.UpdateSourceUnavailable() {
				t.Fatalf("failed manifest source returned %v", err)
			}
			body, err = source.Open(t.Context(), "https://example.com/archive")
			if body != nil || !errors.Is(err, proxyErr) || err.Error() != locales.UpdateSourceUnavailable() {
				t.Fatalf("failed archive source returned %v", err)
			}
		})
	}
}

func TestUpdateSourceRepairPublishesSnapshot(t *testing.T) {
	dataDir := t.TempDir()
	path := app.SettingsPath(dataDir)
	if err := os.WriteFile(path, []byte(`{"network.proxy":{"mode":"bad-mode"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	proxy, proxyErr := configureProxy(dataDir)
	if proxy == nil || proxyErr == nil {
		t.Fatal("expected a repairable service and its startup error")
	}
	var sources []mygo.UpdateSource
	stop := configureUpdateSource(proxy, proxyErr, func(source mygo.UpdateSource) { sources = append(sources, source) })
	if stop == nil || len(sources) != 1 {
		t.Fatal("repairable service did not publish its initial source")
	}
	defer stop()
	if err := os.WriteFile(path, []byte(`{"network.proxy":{"mode":"direct"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := proxy.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0] == sources[1] {
		t.Fatal("reload did not publish a new update source")
	}
	body, err := sources[0].Open(t.Context(), "https://example.com/archive")
	diagnostic, ok := errors.AsType[*netproxy.Error](err)
	if body != nil || !ok || diagnostic.Kind != netproxy.KindConfig || err.Error() != locales.UpdateProxyConfigurationFailed() {
		t.Fatalf("original source no longer retains its snapshot: %v", err)
	}
	client, err := proxy.Current().Client(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	client.CloseIdleConnections()
}

func TestUpdateSourceLocalizesErrors(t *testing.T) {
	t.Cleanup(func() { i18n.SetLocaleFunc(mygo.App.Locale) })
	missing := &netproxy.Error{Kind: netproxy.KindCredentialMissing}
	for _, tc := range []struct{ language, missing, stall string }{
		{"en", "The proxy credentials are no longer available. Check for updates again.", "The update download stopped receiving data."},
		{"zh-Hans", "代理凭据已不可用，请重新检查更新。", "更新下载已停止接收数据。"},
		{"zh-Hant", "代理伺服器的憑證已無法使用，請重新檢查更新。", "更新下載已停止接收資料。"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return tc.language })
			_, err := localizedUpdateResponse(nil, missing)
			if !errors.Is(err, missing) || err.Error() != tc.missing {
				t.Fatalf("localized credential diagnostic = %v", err)
			}
			body, err := localizedUpdateResponse(updateTestBody{appupdate.ErrStalled}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := body.Read(make([]byte, 1)); !errors.Is(err, appupdate.ErrStalled) || err.Error() != tc.stall {
				t.Fatalf("localized read diagnostic = %v", err)
			}
			if err := body.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	body := localizedUpdateBody{updateTestBody{io.EOF}}
	if _, err := body.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("body EOF = %v", err)
	}
}

type updateTestBody struct{ err error }

func (b updateTestBody) Read([]byte) (int, error) { return 0, b.err }
func (updateTestBody) Close() error               { return nil }
