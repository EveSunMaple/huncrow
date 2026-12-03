package appupdate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestUpdateSourceConcurrentClose(t *testing.T) {
	release := make(chan struct{})
	canceled := make(chan string, 2)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-r.Context().Done():
			canceled <- r.URL.Path
		case <-release:
			fmt.Fprint(w, "archive")
		}
	}))
	t.Cleanup(origin.Close)
	secrets := &updateSecrets{values: make(map[string][]byte)}
	service := proxyService(t, netproxy.Options{Secrets: secrets})
	snapshot := saveUpdateProxy(t, service, serverPort(t, origin), "bypass", "bypass-test-password")
	source := localSource(t, origin, "/first", snapshot)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	first, err := source.Manifest(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := source.Open(ctx, origin.URL+"/second")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-canceled:
		if path != "/first" {
			t.Fatalf("closing the first response canceled %s", path)
		}
	case <-ctx.Done():
		t.Fatal("closing the first response did not cancel its request")
	}
	close(release)
	result, err := io.ReadAll(second)
	if err != nil || string(result) != "archive" || secrets.gets.Load() != 0 {
		t.Fatalf("closing one bypassed response affected another: body=%q err=%v lookups=%d", result, err, secrets.gets.Load())
	}
}

func saveUpdateProxy(t *testing.T, service *netproxy.Service, port int, user, password string) netproxy.Snapshot {
	t.Helper()
	previous := service.Current()
	config := previous.Config
	config.Mode, config.Host, config.Port = settings.ProxyModeHTTP, "127.0.0.1", port
	config.Auth, config.Username = true, user
	snapshot, err := service.Save(t.Context(), netproxy.Draft{BaseRevision: previous.Revision, Config: config, Password: []byte(password)})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

type updateSecrets struct {
	mu     sync.Mutex
	values map[string][]byte
	gets   atomic.Int32
}

func (s *updateSecrets) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets.Add(1)
	value, ok := s.values[key]
	if !ok {
		return nil, netproxy.ErrSecretNotFound
	}
	return slices.Clone(value), nil
}

func (s *updateSecrets) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = slices.Clone(value)
	return nil
}

func (s *updateSecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}
