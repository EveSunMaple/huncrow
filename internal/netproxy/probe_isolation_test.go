package netproxy

import (
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestProxySnapshotIsolation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var hitsA, hitsB atomic.Int32
	proxyA := probeHTTPProxy(t, nil, func(r *http.Request) int {
		hitsA.Add(1)
		if r.URL.Path == "/slow" {
			close(started)
			<-release
		}
		return http.StatusCreated
	})
	t.Cleanup(unblock)
	proxyB := probeHTTPProxy(t, nil, func(_ *http.Request) int {
		hitsB.Add(1)
		return http.StatusAccepted
	})
	service := newProxy(t, filepath.Join(t.TempDir(), "settings.json"), nil)
	target := "http://" + probeHost
	savedA := saveProxy(t, service, probeDraft(t, service, settings.ProxyModeHTTP, proxyA.Listener.Addr().String(), target))
	base := &http.Client{Transport: localProbeTransport(t, nil)}
	oldClient, err := savedA.Client(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	defer oldClient.CloseIdleConnections()

	type observation struct {
		status int
		err    error
	}
	inFlight := make(chan observation, 1)
	go func() {
		status, err := snapshotProbeHEAD(t, oldClient, target+"/slow")
		inFlight <- observation{status, err}
	}()
	awaitProbeSignal(t, started)

	draftB := probeDraft(t, service, settings.ProxyModeHTTP, proxyB.Listener.Addr().String(), target)
	result, err := service.test(t.Context(), draftB, localProbeTransport(t, nil))
	requireProbe(t, result, err, RouteManual, http.StatusAccepted, "")
	if service.Current().Revision != savedA.Revision {
		t.Fatal("testing the draft published its route")
	}
	if status, err := snapshotProbeHEAD(t, oldClient, target+"/before-save"); err != nil || status != http.StatusCreated {
		t.Fatalf("untouched client lost its route during the draft test: status=%d err=%v", status, err)
	}

	saveProxy(t, service, draftB)
	newClient, err := service.Current().Client(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	defer newClient.CloseIdleConnections()
	if status, err := snapshotProbeHEAD(t, newClient, target+"/after-save"); err != nil || status != http.StatusAccepted {
		t.Fatalf("new client did not use the published proxy: status=%d err=%v", status, err)
	}
	unblock()
	if finished := awaitProbeSignal(t, inFlight); finished.err != nil || finished.status != http.StatusCreated {
		t.Fatalf("old request failed after saving the new snapshot: status=%d err=%v", finished.status, finished.err)
	}
	if hitsA.Load() != 2 || hitsB.Load() != 2 {
		t.Fatalf("unexpected request counts across snapshots: A=%d B=%d", hitsA.Load(), hitsB.Load())
	}
}

func snapshotProbeHEAD(t *testing.T, client *http.Client, target string) (int, error) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, target, nil)
	if err != nil {
		return 0, err
	}
	response, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	return response.StatusCode, response.Body.Close()
}
