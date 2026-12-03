package netproxy

import (
	"cmp"
	"encoding/base64"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const redactedDiagnostic = "[redacted]"
const minCredentialFragment = 5

var diagnosticAuthorizationHeader = regexp.MustCompile(`(?i)(?:^|[^a-z0-9!#$%&'*+\-.^_\x60|~])["']?(?:proxy-)?authorization["']?[ \t]*:[ \t]*([^ \t\r\n][^\r\n]*)`)
var diagnosticURLUserinfo = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://([^[:space:]/?#"<>]+)@`)

// Redact removes known proxy endpoints and credentials, authorization values,
// and URL userinfo from diagnostic text.
// Pass complete diagnostic lines. If input was truncated before redaction,
// use a safe error category for fragments whose origin cannot be determined.
func Redact(text string, childEnv []string) string {
	if text == "" {
		return ""
	}
	forms := make(map[string]bool)
	for _, entry := range childEnv {
		key, value, ok := strings.Cut(entry, "=")
		if index, _ := proxyEnvKey(key, true); !ok || index < 0 || index >= 3 || value == "" {
			continue
		}
		if !addProxyDiagnosticForms(forms, value) {
			return redactedDiagnostic
		}
	}
	return redactDiagnosticForms(text, forms)
}

func addProxyDiagnosticForms(forms map[string]bool, endpoint string) bool {
	addDiagnosticForms(forms, endpoint, false)
	value := strings.TrimSpace(endpoint)
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	u, err := url.Parse(value)
	if err != nil {
		// A malformed authenticated URL may have credentials we cannot parse.
		return !strings.Contains(value, "@")
	}
	addDiagnosticForms(forms, u.String(), false)
	if u.User == nil {
		return true
	}
	authority := value[2:]
	if u.Scheme != "" {
		authority = value[len(u.Scheme)+3:]
	}
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	rawUserinfo := authority[:strings.LastIndexByte(authority, '@')]
	rawUser, rawPassword, _ := strings.Cut(rawUserinfo, ":")
	user := u.User.Username()
	password, hasPassword := u.User.Password()
	if strings.ContainsAny(user, "\r\n") || strings.ContainsAny(password, "\r\n") {
		// Parts of a decoded credential can appear on separate diagnostic lines.
		return false
	}
	addDiagnosticForms(forms, user, !hasPassword)
	addDiagnosticForms(forms, rawUserinfo, true)
	addDiagnosticForms(forms, u.User.String(), true)
	if hasPassword {
		if utf8.RuneCountInString(password) <= minCredentialFragment {
			return false
		}
		addDiagnosticForms(forms, rawUser, false)
		addDiagnosticForms(forms, rawPassword, true)
		addDiagnosticSecret(forms, password)
	}
	// net/http sends Basic for any non-nil URL userinfo, also when no password was specified.
	pair := user + ":" + password
	if pair == ":" {
		addDiagnosticForms(forms, base64.StdEncoding.EncodeToString([]byte(pair)), true)
	} else {
		addDiagnosticSecret(forms, pair)
	}
	return true
}

func addDiagnosticSecret(forms map[string]bool, value string) {
	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	addDiagnosticForms(forms, value, true)
	addDiagnosticForms(forms, encoded, true)
	addDiagnosticForms(forms, strings.TrimRight(encoded, "="), true)
}

func addDiagnosticForms(forms map[string]bool, value string, credential bool) {
	if value == "" {
		return
	}
	for _, form := range []string{value, url.User(value).String(), url.PathEscape(value), url.QueryEscape(value)} {
		forms[form] = forms[form] || credential
	}
}

type diagnosticSpan struct{ start, end int }

func redactDiagnosticForms(text string, forms map[string]bool) string {
	normalized := upperPercentEscapes(text)
	var spans []diagnosticSpan
	for _, match := range diagnosticAuthorizationHeader.FindAllStringSubmatchIndex(text, -1) {
		spans = append(spans, diagnosticSpan{match[2], match[3]})
	}
	// Work on the authority so malformed hosts and paths do not prevent masking.
	for _, match := range diagnosticURLUserinfo.FindAllStringSubmatchIndex(text, -1) {
		spans = append(spans, diagnosticSpan{match[2], match[3]})
	}
	for form := range forms {
		spans = appendDiagnosticMatches(spans, text, form)
		if normalizedForm := upperPercentEscapes(form); normalized != text || normalizedForm != form {
			spans = appendDiagnosticMatches(spans, normalized, normalizedForm)
		}
	}
	// Merge overlapping matches so a complete match cannot hide part of another credential.
	slices.SortFunc(spans, func(a, b diagnosticSpan) int { return cmp.Compare(a.start, b.start) })
	merged := spans[:0]
	for _, span := range spans {
		if last := len(merged) - 1; last >= 0 && span.start <= merged[last].end {
			merged[last].end = max(merged[last].end, span.end)
		} else {
			merged = append(merged, span)
		}
	}
	for form, credential := range forms {
		if credential && (partialDiagnosticCredential(text, form, merged) ||
			partialDiagnosticCredential(normalized, upperPercentEscapes(form), merged)) {
			return redactedDiagnostic
		}
	}
	if len(merged) == 0 {
		return text
	}
	var result strings.Builder
	offset := 0
	for _, span := range merged {
		result.WriteString(text[offset:span.start])
		result.WriteString(redactedDiagnostic)
		offset = span.end
	}
	result.WriteString(text[offset:])
	return result.String()
}

func appendDiagnosticMatches(spans []diagnosticSpan, text, form string) []diagnosticSpan {
	for offset := 0; offset < len(text); {
		index := strings.Index(text[offset:], form)
		if index < 0 {
			break
		}
		start := offset + index
		spans = append(spans, diagnosticSpan{start, start + len(form)})
		offset = start + 1
	}
	return spans
}

func partialDiagnosticCredential(text, credential string, masked []diagnosticSpan) bool {
	var prefix, suffix int
	if len(masked) > 0 {
		if first := masked[0]; first.start == 0 {
			prefix = first.end
		}
		if last := masked[len(masked)-1]; last.end == len(text) {
			suffix = last.end - last.start
		}
	}
	for n := min(len(text), len(credential)-1); n >= minCredentialFragment; n-- {
		if n > suffix && strings.HasSuffix(text, credential[:n]) ||
			n > prefix && strings.HasPrefix(text, credential[len(credential)-n:]) {
			return true
		}
	}
	return false
}

func upperPercentEscapes(value string) string {
	if !strings.Contains(value, "%") {
		return value
	}
	p := []byte(value)
	for i := 0; i+2 < len(p); i++ {
		if p[i] != '%' {
			continue
		}
		for j := i + 1; j <= i+2; j++ {
			if p[j] >= 'a' && p[j] <= 'f' {
				p[j] -= 'a' - 'A'
			}
		}
	}
	return string(p)
}
