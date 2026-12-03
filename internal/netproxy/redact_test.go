package netproxy

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestProxyRedaction(t *testing.T) {
	username := "test user@org"
	password := "fake-redaction@:%/?+ secret"
	user := url.UserPassword(username, password)
	endpoint := (&url.URL{Scheme: "http", Host: "proxy.test:8118", User: user}).String()
	pair := username + ":" + password
	basic := base64.StdEncoding.EncodeToString([]byte(pair))
	env := []string{"http_proxy=" + endpoint, "HTTP_PROXY=" + endpoint, "GOPROXY=preserve-this", "NO_PROXY=private.test"}
	for _, tc := range []struct {
		name, form string
	}{
		{"full proxy URL", endpoint},
		{"URL encoded proxy URL", url.QueryEscape(endpoint)},
		{"encoded userinfo", user.String()},
		{"raw userinfo", pair},
		{"raw password", password},
		{"raw username", username},
		{"path encoded password", url.PathEscape(password)},
		{"query encoded password", url.QueryEscape(password)},
		{"percent escapes with lowercase hex", strings.ReplaceAll(url.QueryEscape(password), "%3A", "%3a")},
		{"basic token", basic},
		{"unpadded basic token", strings.TrimRight(basic, "=")},
		{"percent escaped basic token", url.QueryEscape(basic)},
		{"base64 password", base64.StdEncoding.EncodeToString([]byte(password))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diagnostic := "failed with value " + tc.form + " after connecting"
			if Redact(diagnostic, env) != "failed with value "+redactedDiagnostic+" after connecting" {
				t.Fatal("diagnostic did not redact the complete credential while preserving surrounding text")
			}
		})
	}
	t.Run("scheme-less inherited endpoints and casing", func(t *testing.T) {
		value := user.String() + "@proxy.test:8118"
		diagnostic := "retry " + value + " failed"
		if Redact(diagnostic, []string{"All_Proxy=" + value}) != "retry "+redactedDiagnostic+" failed" {
			t.Fatal("a scheme-less auth endpoint was not redacted as a unit")
		}
	})
	t.Run("truncated credential", func(t *testing.T) {
		for _, text := range []string{
			"proxy credential " + password[:8], password[8:] + " from proxy",
			password + " then " + password[:8], password[8:] + " then " + password,
		} {
			if Redact(text, env) != redactedDiagnostic {
				t.Fatal("diagnostic contained a recognizable fragment of a credential")
			}
		}
	})
	t.Run("short and malformed credentials", func(t *testing.T) {
		for _, env := range [][]string{{"ALL_PROXY=http://user:xy@proxy.test:8118"}, {"http_proxy=http://user:fake%GGpassword@proxy.test"}} {
			if Redact("could not connect using the proxy", env) != redactedDiagnostic {
				t.Fatal("diagnostic was retained despite unclassifiable credential fragments")
			}
		}
	})
	t.Run("unrelated diagnostics", func(t *testing.T) {
		const diagnostic = "lowercase escape %2f, preserve-this, private.test"
		if Redact(diagnostic, env) != diagnostic || Redact("", env) != "" {
			t.Fatal("redaction changed an unrelated diagnostic")
		}
	})
}

func TestProxyRedactionOriginalUserinfo(t *testing.T) {
	const rawUser, rawPassword = "%54race-user", "%41uth-%2fword"
	const user, password = "Trace-user", "Auth-/word"
	const token, rawToken = "Token-value", "%54oken-value"
	for _, tc := range []struct {
		name, userinfo, value string
	}{
		{"raw userinfo", rawUser + ":" + rawPassword, rawUser + ":" + rawPassword},
		{"raw encoded username", rawUser + ":" + rawPassword, rawUser},
		{"raw encoded password", rawUser + ":" + rawPassword, "%41uth-%2Fword"},
		{"decoded password", rawUser + ":" + rawPassword, password},
		{"decoded basic pair", rawUser + ":" + rawPassword, base64.StdEncoding.EncodeToString([]byte(user + ":" + password))},
		{"raw encoded token", rawToken, rawToken},
		{"decoded token", rawToken, token},
		{"basic token without password", rawToken, base64.StdEncoding.EncodeToString([]byte(token + ":"))},
		{"basic token for empty userinfo", "", base64.StdEncoding.EncodeToString([]byte(":"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := []string{"HTTP_PROXY=http://" + tc.userinfo + "@proxy.test:8118"}
			diagnostic := "field: " + tc.value + " finished"
			if Redact(diagnostic, env) != "field: "+redactedDiagnostic+" finished" {
				t.Fatal("standalone field exposed a credential or altered surrounding text")
			}
		})
	}
}

func TestProxyRedactionAuthorizationHeaders(t *testing.T) {
	const prefix = "trace\nX-Authorization: preserve this\n> pRoXy-aUtHoRiZaTiOn \t:\t"
	const auth = "\r\nAuthorization: "
	const quoted = "\n  \"proxy-authorization\" : "
	const basic = "\nProxy-Authorization: "
	const next = "\nX-Proxy-Authorization: preserve this\r\nnext"
	text := prefix + "nEgOtIaTe fake-field more data" + auth + "Digest fake-field, key=value" + quoted + "NTLM fake-field" + basic + "bAsIc\tfake-field" + next
	want := prefix + redactedDiagnostic + auth + redactedDiagnostic + quoted + redactedDiagnostic + basic + redactedDiagnostic + next
	for _, env := range [][]string{nil, {"HTTP_PROXY=http://test-user:fake-password@proxy.test"}} {
		if Redact(text, env) != want {
			t.Fatal("authorization header exposed its value or altered other lines")
		}
	}
}

func TestProxyRedactionOverlappingFields(t *testing.T) {
	const password = "left-middle"
	const adjacentPassword = "abcdef-secret"
	env := []string{
		"HTTP_PROXY=http://test-user:" + password + "@proxy.test",
		"HTTPS_PROXY=http://test-user:middle-right@proxy.test",
		"ALL_PROXY=http://test-user:" + adjacentPassword + "@proxy.test",
	}
	for _, tc := range []struct {
		name, text, want string
	}{
		{"overlapping secrets", "trace left-middle-right finished", "trace " + redactedDiagnostic + " finished"},
		{"complete password at start", password + " finished", redactedDiagnostic + " finished"},
		{"complete password at end", "trace " + password, "trace " + redactedDiagnostic},
		{"password beside a percent sign", "trace %" + adjacentPassword + " finished", "trace %" + redactedDiagnostic + " finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if Redact(tc.text, env) != tc.want {
				t.Fatal("overlapping matches exposed credentials or altered surrounding text")
			}
		})
	}
}
