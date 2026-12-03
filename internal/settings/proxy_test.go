package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func TestProxyJSONCRoundTrip(t *testing.T) {
	const original = `// Settings
{
  "workbench.theme": "dark",
  // Proxy header
  "network.proxy": {
    "mode": "http", // Mode note
    "terminal": true,
    "future.proxy": {"list": [1, 2,],}, /* Future proxy note */
  }, // Proxy suffix
  "future.setting": true,
}
`
	path := writeSettings(t, original)
	source, err := LoadProxy(path)
	if err != nil || source.Err != nil || source.Config.Mode != ProxyModeHTTP || !source.Config.Terminal {
		t.Fatalf("LoadProxy = %+v, %v", source, err)
	}
	next := source.Config
	next.Host, next.Port = " [2001:0DB8::1] ", 3128
	next.Auth, next.Username = true, "alice"
	next.CredentialRef = strings.Repeat("a", 32)
	next.NoProxy = []string{"localhost, *.CORP.example ", ".corp.example", "10.1.2.3/8", "2001:0db8::2"}
	next.TestURL = "https://example.test/health"
	if err := SaveProxy(path, source.Config, next); err != nil {
		t.Fatal(err)
	}
	want := next
	want.Host = "2001:db8::1"
	want.NoProxy = []string{"localhost", "corp.example", "10.0.0.0/8", "2001:db8::2"}
	formatted := proxyTestFile(t, path)
	for _, retained := range []string{"// Settings", `"workbench.theme": "dark",`, "// Proxy header",
		`"mode": "http", // Mode note`, `"future.proxy": {"list": [1, 2,],}, /* Future proxy note */`,
		"// Proxy suffix", `"future.setting": true,`, `"credentialRef": "` + next.CredentialRef + `"`} {
		if !strings.Contains(formatted, retained) {
			t.Errorf("missing %q after SaveProxy", retained)
		}
	}
	loaded, warnings, err := Load(path)
	if err != nil || !reflect.DeepEqual(loaded.Proxy, want) || len(warnings) != 1 || warnings[0].Key != "future.setting" {
		t.Fatalf("Load = %+v, warnings = %v, error = %v", loaded.Proxy, warnings, err)
	}
	next = want
	next.Mode = ProxyModeDirect
	if err := SaveProxy(path, want, next); err != nil {
		t.Fatal(err)
	}
	if file := proxyTestFile(t, path); strings.Contains(file, "credentialRef") || strings.Contains(file, "alice") ||
		!strings.Contains(file, "// Mode note") {
		t.Fatalf("switching to direct lost comments or retained authentication: %s", file)
	}
	direct, err := LoadProxy(path)
	if err != nil || direct.Err != nil || direct.Config.Auth || direct.Config.Mode != ProxyModeDirect {
		t.Fatalf("direct LoadProxy = %+v, %v", direct, err)
	}
}

func TestSavePreservesConcurrentProxy(t *testing.T) {
	const rawProxy = `"network.proxy" /* key */ : { /* body */ "mode": "http", "host": "proxy.test", }`
	const source = `{
  "workbench.theme": "dark", /* Proxy note */
  ` + rawProxy + ` /* suffix */
}
`
	t.Run("stale ordinary snapshot", func(t *testing.T) {
		path := writeSettings(t, source)
		stale := Defaults()
		stale.Proxy.Mode = "invalid stale draft"
		stale.EditorWordWrap = true
		if err := Save(path, stale); err != nil {
			t.Fatal(err)
		}
		data := proxyTestFile(t, path)
		if !strings.Contains(data, rawProxy) || !strings.Contains(data, "/* Proxy note */") || !strings.Contains(data, "/* suffix */") {
			t.Fatalf("ordinary save altered proxy bytes: %s", data)
		}
		got, _, err := Load(path)
		if err != nil || got.Proxy.Host != "proxy.test" || !got.EditorWordWrap || got.Theme != ThemeSystem {
			t.Fatalf("Load = %+v, %v", got, err)
		}
	})
	t.Run("invalid proxy object", func(t *testing.T) {
		const proxy = `"network.proxy": [ /* edit me */ 0, ]`
		path := writeSettings(t, "{ "+proxy+" /* annotation */ }")
		next := Defaults()
		next.Theme = ThemeDark
		if err := Save(path, next); err != nil {
			t.Fatal(err)
		}
		if data := proxyTestFile(t, path); !strings.Contains(data, proxy) || !strings.Contains(data, "/* annotation */") {
			t.Fatalf("ordinary save altered malformed proxy bytes: %s", data)
		}
	})
	for _, writer := range []struct {
		name string
		save func(string) error
	}{
		{"ordinary", func(path string) error {
			next := Defaults()
			next.AIDefaultAgent = AIAgentKimi
			return Save(path, next)
		}},
		{"AI partial", func(path string) error { return SaveAIDefaultAgent(path, AIAgentKimi) }},
	} {
		t.Run(writer.name+" writer", func(t *testing.T) {
			path := writeSettings(t, source)
			cfg, err := LoadProxy(path)
			if err != nil || cfg.Err != nil {
				t.Fatalf("LoadProxy = %+v, %v", cfg, err)
			}
			next := cfg.Config
			next.Terminal = true
			errs := make(chan error, 2)
			go func() { errs <- SaveProxy(path, cfg.Config, next) }()
			go func() { errs <- writer.save(path) }()
			for range 2 {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
			got, _, err := Load(path)
			if err != nil || !got.Proxy.Terminal || got.AIDefaultAgent != AIAgentKimi {
				t.Fatalf("Load = %+v, %v", got, err)
			}
		})
	}
}

func TestSaveProxyRejectsConflicts(t *testing.T) {
	t.Run("proxy changes versus unrelated edits", func(t *testing.T) {
		path := writeSettings(t, `{"network.proxy":{"mode":"http","host":"Example.test"}}`)
		previous, err := LoadProxy(path)
		if err != nil || previous.Err != nil {
			t.Fatalf("LoadProxy = %+v, %v", previous, err)
		}
		externalEdit := `{"workbench.theme":"light","network.proxy":{"mode":"HTTP","host":"example.test", "unknown": 7}}`
		if err := os.WriteFile(path, []byte(externalEdit), 0o600); err != nil {
			t.Fatal(err)
		}
		next := previous.Config
		next.Mode = ProxyModeSOCKS5
		if err := SaveProxySource(t.Context(), path, previous, next); err != nil {
			t.Fatal(err)
		}
		committed := proxyTestFile(t, path)
		if !strings.Contains(committed, `"workbench.theme":"light"`) || !strings.Contains(committed, `"unknown": 7`) {
			t.Fatalf("concurrent external settings lost: %s", committed)
		}
		if err := SaveProxy(path, previous.Config, next); !errors.Is(err, fsutil.ErrDestinationChanged) {
			t.Fatalf("SaveProxy = %v, want destination changed", err)
		}
		if got := proxyTestFile(t, path); got != committed {
			t.Fatalf("conflicting save changed the source: %s", got)
		}
	})
	t.Run("invalid source repair", func(t *testing.T) {
		path := writeSettings(t, `{"network.proxy":{"mode":null,"terminal":true}}`)
		previous, err := LoadProxy(path)
		if err != nil || previous.Err == nil || !previous.Config.Terminal {
			t.Fatalf("LoadProxy = %+v, %v", previous, err)
		}
		edited := `{"network.proxy":{"mode":"bad","terminal":true}}`
		if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
			t.Fatal(err)
		}
		next := Defaults().Proxy
		if err := SaveProxySource(t.Context(), path, previous, next); !errors.Is(err, fsutil.ErrDestinationChanged) {
			t.Fatalf("SaveProxySource = %v, want destination changed", err)
		}
		previous, err = LoadProxy(path)
		if err != nil || previous.Err == nil {
			t.Fatalf("LoadProxy = %+v, %v", previous, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := SaveProxySource(ctx, path, previous, next); !errors.Is(err, context.Canceled) {
			t.Fatalf("SaveProxySource = %v, want canceled", err)
		}
		if got := proxyTestFile(t, path); got != edited {
			t.Fatalf("canceled repair changed the source: %s", got)
		}
		if err := SaveProxySource(t.Context(), path, previous, next); err != nil {
			t.Fatal(err)
		}
		repaired, err := LoadProxy(path)
		if err != nil || repaired.Err != nil || !reflect.DeepEqual(repaired.Config, next) {
			t.Fatalf("LoadProxy = %+v, %v", repaired, err)
		}
	})
	t.Run("document syntax error", func(t *testing.T) {
		const bad = `{"network.proxy": {"mode": "http"`
		path := writeSettings(t, bad)
		if _, err := LoadProxy(path); err == nil {
			t.Fatal("LoadProxy accepted malformed JSONC")
		}
		if err := SaveProxy(path, Defaults().Proxy, Defaults().Proxy); err == nil {
			t.Fatal("SaveProxy accepted malformed JSONC")
		}
		if got := proxyTestFile(t, path); got != bad {
			t.Fatalf("malformed file was overwritten: %s", got)
		}
	})
}

func TestProxySettingsDefaults(t *testing.T) {
	want := ProxyConfig{Mode: "system", Host: "127.0.0.1", Port: 7894,
		NoProxy: []string{"localhost", "127.0.0.1", "::1"}, TestURL: "https://github.com"}
	for _, path := range []string{filepath.Join(t.TempDir(), "missing.json"),
		writeSettings(t, `{"workbench.theme":"dark","lsp.enabled":false,"ai.enabled":false}`),
		writeSettings(t, `{"network.proxy":{}}`)} {
		source, err := LoadProxy(path)
		if err != nil || source.Err != nil || !reflect.DeepEqual(source.Config, want) {
			t.Fatalf("LoadProxy = %+v, %v", source, err)
		}
		cfg, _, err := Load(path)
		if err != nil || !reflect.DeepEqual(cfg.Proxy, want) {
			t.Fatalf("Load = %+v, %v", cfg.Proxy, err)
		}
		clone := cfg.Clone()
		clone.Proxy.NoProxy[0] = "changed"
		normalized, err := NormalizeProxy(cfg.Proxy)
		if err != nil {
			t.Fatal(err)
		}
		normalized.NoProxy[1] = "changed"
		if !reflect.DeepEqual(cfg.Proxy, want) || !reflect.DeepEqual(Defaults().Proxy, want) {
			t.Fatal("sharing NO_PROXY storage across snapshots")
		}
	}
	t.Run("new file and explicit empty bypass", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		cfg := want
		cfg.NoProxy = []string{}
		if err := SaveProxy(path, want, cfg); err != nil {
			t.Fatal(err)
		}
		if got := proxyTestFile(t, path); !strings.Contains(got, `"noProxy":[]`) {
			t.Fatalf("empty bypass lost: %s", got)
		}
		if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("settings file stat = %v, %v", info, err)
		}
	})
	t.Run("invalid public fields", func(t *testing.T) {
		for _, test := range []struct{ field, value string }{
			{"", "null"}, {"", "[]"}, {"mode", `{"mode":"auto"}`}, {"mode", `{"mode":null}`},
			{"host", `{"mode":"http","host":"proxy.test:1234"}`}, {"host", `{"mode":"http","host":"http://proxy.test"}`},
			{"port", `{"mode":"socks5","port":65536}`}, {"port", `{"port":1.2}`},
			{"auth", `{"auth":"false"}`}, {"username", `{"mode":"http","auth":true,"username":"bad:username"}`},
			{"noProxy", `{"noProxy":["*,corp.test"]}`}, {"noProxy", `{"noProxy":["*..corp.test"]}`},
			{"noProxy", `{"noProxy":[null]}`}, {"noProxy", `{"noProxy":["corp.test:80"]}`},
			{"testURL", `{"testURL":"https://user:private@site.test"}`}, {"testURL", `{"testURL":"https://site.test:99999"}`},
			{"testURL", `{"testURL":"https://site.test?"}`}, {"testURL", `{"testURL":"https://site.test#"}`},
			{"terminal", `{"terminal":null}`}, {"credentialRef", `{"credentialRef":"private"}`},
		} {
			path := writeSettings(t, `{"network.proxy":`+test.value+`}`)
			source, err := LoadProxy(path)
			var field *ProxyFieldError
			_, warnings, loadErr := Load(path)
			if err != nil || loadErr != nil || !errors.As(source.Err, &field) || field.Field != test.field ||
				len(warnings) != 1 || warnings[0].Key != proxyKey || !strings.Contains(warnings[0].Msg, test.field) ||
				strings.Contains(warnings[0].Msg, "private") {
				t.Fatalf("LoadProxy(%s) = %+v, %v, settings warnings = %v, error = %v", test.value, source, err, warnings, loadErr)
			}
		}
	})
	t.Run("exclusive star after deduplication", func(t *testing.T) {
		cfg := want
		cfg.NoProxy = []string{" *, *, "}
		got, err := NormalizeProxy(cfg)
		if err != nil || !slices.Equal(got.NoProxy, []string{"*"}) {
			t.Fatalf("NormalizeProxy = %v, %v", got.NoProxy, err)
		}
	})
}

func proxyTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
