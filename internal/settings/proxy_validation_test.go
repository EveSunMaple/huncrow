package settings

import (
	"errors"
	"strings"
	"testing"
)

func TestSaveProxyRejectsHostWithUserinfo(t *testing.T) {
	const original = `{"network.proxy":{"mode":"http","host":"proxy.test","port":3128}}`
	for _, mode := range []string{ProxyModeDirect, ProxyModeSystem, ProxyModeHTTP, ProxyModeSOCKS5} {
		t.Run(mode, func(t *testing.T) {
			path := writeSettings(t, original)
			previous, err := LoadProxy(path)
			if err != nil || previous.Err != nil {
				t.Fatalf("LoadProxy = %+v, %v", previous, err)
			}
			next := previous.Config
			next.Mode = mode
			next.Host = "http://alice:test-password@proxy.test:3128"
			next.Auth, next.Username = true, "alice"
			err = SaveProxySource(t.Context(), path, previous, next)
			var field *ProxyFieldError
			if !errors.As(err, &field) || field.Field != "host" || strings.Contains(err.Error(), "test-password") {
				t.Errorf("SaveProxySource = %v, want a host error without the input", err)
			}
			if got := proxyTestFile(t, path); got != original {
				t.Error("invalid host changed the settings file")
			}
		})
	}
}

func TestNormalizeProxyNonmanualHost(t *testing.T) {
	for _, mode := range []string{ProxyModeSystem, ProxyModeDirect} {
		for _, test := range []struct{ input, want string }{
			{"", ""}, {" Proxy.EXAMPLE ", "proxy.example"}, {"[2001:0DB8::1]", "2001:db8::1"},
		} {
			cfg := Defaults().Proxy
			cfg.Mode, cfg.Host = mode, test.input
			got, err := NormalizeProxy(cfg)
			if err != nil || got.Host != test.want {
				t.Errorf("NormalizeProxy(%s, %q) host = %q, %v, want %q", mode, test.input, got.Host, err, test.want)
			}
		}
	}
}

func TestProxySourceCredentialRef(t *testing.T) {
	const ref = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const endpoint = `"host":" 127.0.0.1 ","port":7894,`
	const original = `{"network.proxy":{"mode":" HTTP ",` + endpoint +
		`"auth":true,"username":"alice","credentialRef":"` + ref + `","terminal":true}}`
	for _, test := range []struct {
		name, from, to, invalidField string
		wantRef                      string
	}{
		{"valid", "", "", "", ref},
		{"omitted default endpoint", endpoint, "", "", ref},
		{"invalid test URL", `"terminal":true`, `"testURL":"invalid"`, "testURL", ref},
		{"invalid bypass", `"terminal":true`, `"noProxy":["bad:port"]`, "noProxy", ref},
		{"invalid terminal", `"terminal":true`, `"terminal":null`, "terminal", ref},
		{"invalid host type", `" 127.0.0.1 "`, `false`, "host", ""},
		{"invalid port type", `7894`, `"7894"`, "port", ""},
		{"invalid mode type", `" HTTP "`, `null`, "mode", ""},
		{"invalid auth type", `"auth":true`, `"auth":"true"`, "auth", ""},
		{"invalid username type", `"alice"`, `0`, "username", ""},
		{"invalid reference type", `"` + ref + `"`, `true`, "credentialRef", ""},
		{"invalid mode", `" HTTP "`, `"auto"`, "mode", ""},
		{"invalid host", `" 127.0.0.1 "`, `"alice@proxy.test"`, "host", ""},
		{"invalid port", `7894`, `65536`, "port", ""},
		{"invalid username", `"alice"`, `"alice:bad"`, "username", ""},
		{"invalid reference", ref, "arbitrary-platform-key", "credentialRef", ""},
		{"auth off", `"auth":true`, `"auth":false`, "", ""},
		{"system mode", `" HTTP "`, `"system"`, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeSettings(t, strings.Replace(original, test.from, test.to, 1))
			source, err := LoadProxy(path)
			if err != nil {
				t.Fatal(err)
			}
			if test.invalidField == "" {
				if source.Err != nil {
					t.Fatal(source.Err)
				}
			} else {
				var field *ProxyFieldError
				if !errors.As(source.Err, &field) || field.Field != test.invalidField {
					t.Fatalf("LoadProxy error = %v, want error for %s", source.Err, test.invalidField)
				}
			}
			if got := source.CredentialRef(); got != test.wantRef {
				t.Errorf("CredentialRef = %q, want %q", got, test.wantRef)
			}
		})
	}

	config := Defaults().Proxy
	config.Mode, config.Auth, config.Username, config.CredentialRef = ProxyModeHTTP, true, "alice", ref
	if got := (ProxySource{Config: config}).CredentialRef(); got != ref {
		t.Errorf("CredentialRef for typed source = %q, want %q", got, ref)
	}
}
