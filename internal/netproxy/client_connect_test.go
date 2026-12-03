package netproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxyConnectBaselinePolicy(t *testing.T) {
	const proxyAddress = "selected-proxy.invalid:8080"
	const target = "https://" + probeHost
	const unsafeText = "credential or proxy response text"
	for _, tc := range []struct {
		name         string
		status       int
		kind         string
		hookCause    error
		wantCause    error
		selectedAuth bool
	}{
		{"407 takes precedence over hook cancellation", http.StatusProxyAuthRequired, KindAuth, context.Canceled, nil, false},
		{"hook can reject CONNECT success", http.StatusOK, KindNetwork, fs.ErrPermission, fs.ErrPermission, false},
		{"selected proxy authentication is retained", http.StatusBadGateway, KindNetwork, nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newPolicyService(t, Options{Secrets: newMemorySecrets()})
			draft := probeDraft(t, service, settings.ProxyModeHTTP, proxyAddress, target)
			if tc.selectedAuth {
				draft = authenticateProbe(draft)
			}
			snapshot := saveProxy(t, service, draft)
			var hookCalls atomic.Int32
			hookErr := errors.New(unsafeText)
			if tc.hookCause != nil {
				hookErr = fmt.Errorf("%s: %w", unsafeText, tc.hookCause)
			}
			baselineURL := &url.URL{Scheme: "http", Host: "baseline-proxy.invalid:8080"}
			base := &http.Transport{
				Proxy: http.ProxyURL(baselineURL),
				ProxyConnectHeader: http.Header{
					"Proxy-Authorization": {"old canonical auth"},
					"proxy-authorization": {"old lower-case auth"},
					"X-Connect-Option":    {"keep this"},
				},
				DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
					if address != proxyAddress {
						return nil, fmt.Errorf("unexpected test address %q", address)
					}
					return policyPipe(t, func(conn net.Conn) {
						servePolicyCONNECT(t, conn, tc.status, unsafeText, tc.selectedAuth)
					}), nil
				},
				OnProxyConnectResponse: func(_ context.Context, _ *url.URL, _ *http.Request, response *http.Response) error {
					hookCalls.Add(1)
					response.StatusCode = http.StatusOK
					return hookErr
				},
			}
			client, err := snapshot.Client(t.Context(), &http.Client{Transport: base})
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			_, err = localPolicyHEAD(t, client, target)
			failure, ok := errors.AsType[*Error](err)
			if !ok || failure.Kind != tc.kind || failure.StatusCode != tc.status {
				t.Fatalf("CONNECT error=%v, want kind=%s status=%d", err, tc.kind, tc.status)
			}
			if hookCalls.Load() != 1 || strings.Contains(err.Error(), unsafeText) || errors.Is(err, hookErr) || errors.Unwrap(failure) != tc.wantCause {
				t.Fatal("CONNECT hook invocation or safe error chain is incorrect")
			}
			if base.ProxyConnectHeader.Get("Proxy-Authorization") != "old canonical auth" ||
				base.ProxyConnectHeader["proxy-authorization"][0] != "old lower-case auth" ||
				base.ProxyConnectHeader.Get("X-Connect-Option") != "keep this" {
				t.Fatal("client changed the baseline's CONNECT headers")
			}
			if tc.status == http.StatusProxyAuthRequired {
				result, err := service.test(t.Context(), edit(snapshot), base)
				requireProbe(t, result, err, RouteManual, http.StatusProxyAuthRequired, KindAuth)
			}
		})
	}
}

func servePolicyCONNECT(t *testing.T, conn net.Conn, status int, reason string, selectedAuth bool) {
	t.Helper()
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil || req.Method != http.MethodConnect || req.Host != probeHost+":443" {
		t.Errorf("invalid CONNECT request, error=%v", err)
		return
	}
	auth := req.Header.Values("Proxy-Authorization")
	if selectedAuth && (len(auth) != 1 || !hasProbeBasicAuth(req)) || !selectedAuth && len(auth) != 0 {
		t.Error("CONNECT received unexpected authentication from the baseline")
	}
	if req.Header.Get("X-Connect-Option") != "keep this" {
		t.Error("CONNECT lost an unrelated baseline header")
	}
	if _, err := io.WriteString(conn, fmt.Sprintf("HTTP/1.1 %d %s\r\nContent-Length: 0\r\n\r\n", status, reason)); err != nil {
		t.Error(err)
	}
}
