package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

type fakeProxyService struct {
	mu      sync.Mutex
	current netproxy.Snapshot
	testFn  func(context.Context, netproxy.Draft) (netproxy.ProbeResult, error)
	saveFn  func(context.Context, netproxy.Draft) (netproxy.Snapshot, error)
}

func (f *fakeProxyService) Current() netproxy.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := f.current
	cp.Config.NoProxy = slices.Clone(cp.Config.NoProxy)
	return cp
}

func (f *fakeProxyService) Test(ctx context.Context, draft netproxy.Draft) (netproxy.ProbeResult, error) {
	f.mu.Lock()
	fn := f.testFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, draft)
	}
	return netproxy.ProbeResult{}, nil
}

func (f *fakeProxyService) Save(ctx context.Context, draft netproxy.Draft) (netproxy.Snapshot, error) {
	f.mu.Lock()
	fn := f.saveFn
	cur := f.current
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, draft)
	}
	return cur, nil
}

type memoryProxySecrets struct {
	mu          sync.Mutex
	values      map[string][]byte
	getErr      error
	setErr      error
	deleteErr   error
	getCalls    int
	setCalls    int
	deleteCalls int
}

func newMemoryProxySecrets() *memoryProxySecrets {
	return &memoryProxySecrets{values: make(map[string][]byte)}
}

func (m *memoryProxySecrets) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getCalls++
	if m.getErr != nil {
		return nil, m.getErr
	}
	v, ok := m.values[key]
	if !ok {
		return nil, netproxy.ErrSecretNotFound
	}
	return slices.Clone(v), nil
}

func (m *memoryProxySecrets) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setCalls++
	if m.setErr != nil {
		return m.setErr
	}
	m.values[key] = slices.Clone(value)
	return nil
}

func (m *memoryProxySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteCalls++
	if m.deleteErr != nil {
		return m.deleteErr
	}
	delete(m.values, key)
	return nil
}

type uiQueue struct {
	ch chan func()
}

func newUIQueue() *uiQueue { return &uiQueue{ch: make(chan func(), 32)} }

func (q *uiQueue) enqueue(fn func()) { q.ch <- fn }

func (q *uiQueue) runOne(t *testing.T) {
	t.Helper()
	select {
	case fn := <-q.ch:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for UI update callback")
	}
}

func (q *uiQueue) drain() int {
	n := 0
	for {
		select {
		case fn := <-q.ch:
			fn()
			n++
		default:
			return n
		}
	}
}

func newProxyTestWorkbench(t *testing.T, svc *netproxy.Service, userData string) (*Workbench, *uiQueue) {
	t.Helper()
	q := newUIQueue()
	w := New(Options{
		UserData:       userData,
		Proxy:          svc,
		SkipOnboarding: true,
	})
	w.updateFn = q.enqueue
	t.Cleanup(w.shutdown)
	return w, q
}

func TestProxySettingsDraft(t *testing.T) {
	t.Run("category and search matching", func(t *testing.T) {
		if got := categoryOf("network.proxy"); got != catProxy {
			t.Fatalf("categoryOf(network.proxy) = %v, want %v", got, catProxy)
		}
		if got := categoryName(catProxy); got != locales.SettingsCatProxy() {
			t.Fatalf("categoryName(catProxy) = %q, want %q", got, locales.SettingsCatProxy())
		}
		w := New(Options{SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		for _, query := range []string{
			"network.proxy",
			locales.SettingsCatProxy(),
			locales.SettingsProxyNetwork(),
			locales.SettingsProxyMode(),
			locales.SettingsProxyModeSystem(),
			locales.SettingsProxyModeDirect(),
			locales.SettingsProxyModeHTTP(),
			locales.SettingsProxyModeSOCKS5(),
			locales.SettingsProxyHost(),
			locales.SettingsProxyPort(),
			locales.SettingsProxyAuth(),
			locales.SettingsProxyUsername(),
			locales.SettingsProxyPassword(),
			locales.SettingsProxyNoProxy(),
			locales.SettingsProxyApplyToTerminal(),
			locales.SettingsProxyTestURL(),
		} {
			q := strings.ToLower(query)
			matches := func(texts ...string) bool {
				for _, text := range texts {
					if strings.Contains(strings.ToLower(text), q) {
						return true
					}
				}
				return false
			}
			if !w.settingMatches("network.proxy", matches) {
				t.Errorf("settingMatches(network.proxy) = false for query %q", query)
			}
		}
		if w.settingMatches("network.proxy", func(texts ...string) bool {
			for _, text := range texts {
				if strings.Contains(strings.ToLower(text), "nonexistent-zzz-token") {
					return true
				}
			}
			return false
		}) {
			t.Error("settingMatches(network.proxy) matched unrelated query")
		}
	})

	t.Run("draft isolation, dirty semantics, stored password, and tab cleanup", func(t *testing.T) {
		dir := t.TempDir()
		secrets := newMemoryProxySecrets()
		svc, err := netproxy.New(netproxy.Options{
			Path:    SettingsPath(dir),
			Secrets: secrets,
		})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}
		// Seed an authenticated HTTP config so we can verify stored-password placeholder semantics.
		initial, err := svc.Save(context.Background(), netproxy.Draft{
			Config: settings.ProxyConfig{
				Mode:     settings.ProxyModeHTTP,
				Host:     "127.0.0.1",
				Port:     7894,
				Auth:     true,
				Username: "alice",
				NoProxy:  []string{"localhost", "127.0.0.1", "::1"},
				TestURL:  "https://github.com",
				Terminal: false,
			},
			BaseRevision: svc.Current().Revision,
			Password:     []byte("s3cr3t"),
		})
		if err != nil {
			t.Fatalf("seed Save: %v", err)
		}
		beforeGetCalls := secrets.getCalls

		w, _ := newProxyTestWorkbench(t, svc, dir)
		w.openSettingsPage()
		w.ensureProxySettingsDraft()

		if secrets.getCalls != beforeGetCalls {
			t.Fatalf("opening proxy settings read secrets (%d -> %d)", beforeGetCalls, secrets.getCalls)
		}
		s := &w.proxySettings
		if s.dirty() {
			t.Fatal("initial draft should not be dirty")
		}
		if s.form.password != "" {
			t.Fatal("initial draft password must never be prefilled")
		}
		if !s.hasStoredPassword() {
			t.Fatal("expected stored password hint for matching saved auth identity")
		}

		// Typing a new password marks draft dirty without mutating w.set.Proxy or disk.
		s.form.password = "new-pass"
		w.onProxyFieldEdited("password")
		if !s.dirty() {
			t.Fatal("typing a new password must mark draft dirty")
		}
		w.commitSettings()
		if w.set.Proxy.Mode != initial.Config.Mode || w.set.Proxy.Username != "alice" {
			t.Fatalf("draft edit leaked into effective settings: %+v", w.set.Proxy)
		}
		if got := svc.Current().Revision; got != initial.Revision {
			t.Fatalf("commitSettings unexpectedly changed proxy revision: %d != %d", got, initial.Revision)
		}

		// Changing host invalidates the stored-password identity.
		s.form.host = "10.0.0.2"
		w.onProxyFieldEdited("host")
		if s.hasStoredPassword() {
			t.Fatal("changing host should clear stored password identity match")
		}
		// Restoring host and clearing password returns to clean state.
		s.form.host = "127.0.0.1"
		s.form.password = ""
		w.onProxyFieldEdited("host")
		if s.dirty() {
			t.Fatal("reverting edits should return draft to clean state")
		}
		if !s.hasStoredPassword() {
			t.Fatal("reverting host should restore stored password identity match")
		}

		// Switching category preserves the draft; split settings tabs share it.
		s.form.host = "proxy.example"
		w.onProxyFieldEdited("host")
		s.form.password = "ephemeral-pw"
		w.onProxyFieldEdited("password")
		w.page.cat = catEditor
		if !s.initialized || s.form.host != "proxy.example" || s.form.password != "ephemeral-pw" {
			t.Fatal("switching settings category dropped draft")
		}

		// Add a second split settings tab: closing only one keeps the draft.
		splitTab := &docTab{id: w.nextID, group: 1, path: settingsPagePath, kind: kindSettings}
		w.nextID++
		w.tabs = append(w.tabs, splitTab)
		firstTabID := w.tabs[0].id
		w.dropTabs([]int{firstTabID})
		if !s.initialized || s.form.password != "ephemeral-pw" {
			t.Fatal("closing one of two split settings tabs dropped shared draft")
		}

		// Closing the last settings tab discards the draft and clears the password.
		w.dropTabs([]int{splitTab.id})
		if s.initialized || s.form.password != "" || s.form.host != "" {
			t.Fatalf("closing last settings tab left draft behind: init=%v host=%q pw=%q", s.initialized, s.form.host, s.form.password)
		}
	})

	t.Run("non-manual draft hides auth password from dirty check and parses port safely", func(t *testing.T) {
		defaults := settings.Defaults().Proxy
		fake := &fakeProxyService{
			current: netproxy.Snapshot{Config: defaults, Revision: 1},
		}
		w, _ := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.ensureProxySettingsDraft()
		s := &w.proxySettings

		// Switch to HTTP, enable auth and enter password, then switch back to system.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		s.form.auth = true
		s.form.username = "u"
		s.form.password = "p"
		w.onProxyFieldEdited("password")
		if !s.dirty() {
			t.Fatal("expected dirty in manual mode with auth")
		}

		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeSystem)
		w.onProxyModeChanged()
		if s.dirty() {
			t.Fatal("switching back to system without changing public non-auth fields should not be dirty")
		}
		// Port parsing rejects non-digits and signs in manual mode.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		for _, bad := range []string{"", "abc", "+7894", "-1", "0", "65536", "7894a"} {
			s.form.port = bad
			draft := s.buildDraft()
			if draft.Config.Port != 0 {
				t.Errorf("parse port %q in manual mode produced %d, want 0", bad, draft.Config.Port)
			}
		}
		s.form.port = " 8080 "
		if got := s.buildDraft().Config.Port; got != 8080 {
			t.Fatalf("parse port ' 8080 ' = %d, want 8080", got)
		}
		// In non-manual mode, an unparseable hidden port falls back to the saved port.
		s.form.port = "bad"
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeDirect)
		w.onProxyModeChanged()
		if got := s.buildDraft().Config.Port; got != defaults.Port {
			t.Fatalf("hidden port fallback in direct mode = %d, want %d", got, defaults.Port)
		}
	})

	t.Run("snapshot updates sync clean drafts and flag conflict on dirty drafts", func(t *testing.T) {
		snap1 := netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1}
		snap2 := netproxy.Snapshot{
			Config:   settings.ProxyConfig{Mode: settings.ProxyModeDirect, Host: "127.0.0.1", Port: 7894, NoProxy: []string{"localhost"}, TestURL: "https://example.com"},
			Revision: 2,
		}
		snap3 := netproxy.Snapshot{
			Config:   settings.ProxyConfig{Mode: settings.ProxyModeHTTP, Host: "10.0.0.9", Port: 3128, NoProxy: []string{"localhost"}, TestURL: "https://example.com"},
			Revision: 3,
		}
		fake := &fakeProxyService{current: snap1}
		w, _ := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.ensureProxySettingsDraft()

		// Clean draft automatically tracks revision 2.
		w.onProxySnapshot(snap2)
		if w.proxySettings.base.Revision != 2 || w.proxySettings.form.mode != settings.ProxyModeDirect {
			t.Fatalf("clean draft did not sync to rev 2: rev=%d mode=%q", w.proxySettings.base.Revision, w.proxySettings.form.mode)
		}
		if w.proxySettings.conflict {
			t.Fatal("clean draft sync should not mark conflict")
		}

		// Dirty draft keeps its edits and shows conflict warning on revision 3.
		w.proxySettings.form.testURL = "https://custom.invalid"
		w.onProxyFieldEdited("testURL")
		w.onProxySnapshot(snap3)
		if !w.proxySettings.conflict {
			t.Fatal("dirty draft should mark conflict on newer snapshot")
		}
		if w.proxySettings.form.testURL != "https://custom.invalid" {
			t.Fatalf("conflict overwrote user edit: %q", w.proxySettings.form.testURL)
		}
		if w.proxySettings.status.kind != proxyStatusConflict || w.proxySettings.status.text() != locales.SettingsProxySaveConflict() {
			t.Fatalf("unexpected conflict status: kind=%v", w.proxySettings.status.kind)
		}
	})

	t.Run("temporary password is bound to auth identity and cleared on change", func(t *testing.T) {
		fake := &fakeProxyService{
			current: netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1},
		}
		w, _ := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.ensureProxySettingsDraft()
		s := &w.proxySettings

		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		s.form.host = "proxy-a.example"
		w.onProxyFieldEdited("host")
		s.form.port = "7894"
		w.onProxyFieldEdited("port")
		s.form.auth = true
		w.onProxyAuthChanged()
		s.form.username = "alice"
		w.onProxyFieldEdited("username")
		s.form.password = "pw-for-a"
		w.onProxyFieldEdited("password")
		genBefore := s.passwordKeyGen

		// Non-identity edits and normalization-equivalent host keep the password.
		s.form.noProxy = "localhost,corp.example"
		w.onProxyFieldEdited("noProxy")
		s.form.terminal = true
		w.onProxyFieldEdited("terminal")
		s.form.testURL = "https://example.org"
		w.onProxyFieldEdited("testURL")
		s.form.host = " PROXY-A.EXAMPLE "
		w.onProxyFieldEdited("host")
		if s.form.password != "pw-for-a" || s.passwordKeyGen != genBefore {
			t.Fatalf("equivalent identity edit unexpectedly cleared password: pw=%q gen=%d->%d",
				s.form.password, genBefore, s.passwordKeyGen)
		}

		// Changing host clears password and rotates input key so proxy B never gets proxy A's password.
		s.form.host = "proxy-b.example"
		w.onProxyFieldEdited("host")
		if s.form.password != "" || s.passwordKeyGen <= genBefore {
			t.Fatalf("changing host did not clear password and rotate key: pw=%q gen=%d->%d",
				s.form.password, genBefore, s.passwordKeyGen)
		}
		if draft := s.buildDraft(); draft.Password != nil {
			t.Fatalf("draft for proxy B still carried password: %q", string(draft.Password))
		}

		// Port, username, mode, and auth-off changes each clear password and rotate key.
		for _, tc := range []struct {
			name   string
			mutate func()
		}{
			{"port", func() {
				s.form.port = "7895"
				w.onProxyFieldEdited("port")
			}},
			{"username", func() {
				s.form.username = "bob"
				w.onProxyFieldEdited("username")
			}},
			{"mode-socks5", func() {
				s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeSOCKS5)
				w.onProxyModeChanged()
			}},
			{"auth-off", func() {
				s.form.auth = false
				w.onProxyAuthChanged()
				s.form.auth = true
				w.onProxyAuthChanged()
			}},
		} {
			s.form.password = "temp-pw"
			w.onProxyFieldEdited("password")
			prevGen := s.passwordKeyGen
			tc.mutate()
			if s.form.password != "" || s.passwordKeyGen <= prevGen {
				t.Errorf("%s: password not cleared or key not rotated (pw=%q gen=%d->%d)",
					tc.name, s.form.password, prevGen, s.passwordKeyGen)
			}
		}
	})

	t.Run("hidden fields use last effective snapshot on submit and dirty check", func(t *testing.T) {
		dir := t.TempDir()
		svc, err := netproxy.New(netproxy.Options{Path: SettingsPath(dir)})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}
		w, q := newProxyTestWorkbench(t, svc, dir)
		w.watchProxy()
		q.runOne(t)
		w.openSettingsPage()
		w.ensureProxySettingsDraft()
		s := &w.proxySettings

		// Enter invalid host, port, and noProxy while in HTTP mode.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		s.form.host = "http://127.0.0.1"
		w.onProxyFieldEdited("host")
		s.form.port = "bad"
		w.onProxyFieldEdited("port")
		s.form.noProxy = "bad host"
		w.onProxyFieldEdited("noProxy")

		// Switch back to system with valid noProxy: hidden invalid host/port must not mark dirty.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeSystem)
		w.onProxyModeChanged()
		s.form.noProxy = s.baseForm.noProxy
		w.onProxyFieldEdited("noProxy")
		if s.dirty() {
			t.Fatal("hidden host/port edits in system mode must not mark draft dirty")
		}
		// User input is still preserved when switching back to HTTP.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		if s.form.host != "http://127.0.0.1" || s.form.port != "bad" {
			t.Fatalf("hidden manual edits were lost on mode switch: host=%q port=%q", s.form.host, s.form.port)
		}

		// With invalid host/port/noProxy in the form, switching to Direct uses the last
		// effective snapshot values so Save succeeds instead of failing on hidden fields.
		s.form.noProxy = "bad host"
		w.onProxyFieldEdited("noProxy")
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeDirect)
		w.onProxyModeChanged()
		if !s.dirty() {
			t.Fatal("changing mode from system to direct should mark draft dirty")
		}
		draft := s.buildDraft()
		if draft.Config.Host != "127.0.0.1" || draft.Config.Port != 7894 || !slices.Equal(draft.Config.NoProxy, []string{"localhost", "127.0.0.1", "::1"}) {
			t.Fatalf("direct draft did not use effective snapshot for hidden fields: %+v", draft.Config)
		}
		w.saveProxySettings()
		q.runOne(t)
		q.runOne(t)
		q.drain()
		if s.status.kind != proxyStatusSaved {
			t.Fatalf("saving direct mode with hidden invalid edits failed: kind=%v", s.status.kind)
		}
	})

	t.Run("stored password placeholder clears when identity changes and PillsDisabled disables cursor", func(t *testing.T) {
		dir := t.TempDir()
		secrets := newMemoryProxySecrets()
		svc, err := netproxy.New(netproxy.Options{Path: SettingsPath(dir), Secrets: secrets})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}
		if _, err := svc.Save(context.Background(), netproxy.Draft{
			Config: settings.ProxyConfig{
				Mode:     settings.ProxyModeHTTP,
				Host:     "127.0.0.1",
				Port:     7894,
				Auth:     true,
				Username: "alice",
				NoProxy:  []string{"localhost"},
				TestURL:  "https://github.com",
			},
			BaseRevision: svc.Current().Revision,
			Password:     []byte("saved-pw"),
		}); err != nil {
			t.Fatalf("seed Save: %v", err)
		}

		w, _ := newProxyTestWorkbench(t, svc, dir)
		w.page.cat = catProxy
		w.openSettingsPage()
		tt := ui.NewTester(w.View, 1100, 800)
		tt.Frame()

		// Stored password placeholder is visible on the password field for the saved identity.
		pwField, ok := tt.AccessByRole(ui.RoleTextField, locales.SettingsProxyPassword())
		if !ok {
			t.Fatal("missing password field")
		}
		if pwField.Placeholder != locales.SettingsProxyPasswordStored() {
			t.Fatalf("password placeholder = %q, want %q", pwField.Placeholder, locales.SettingsProxyPasswordStored())
		}

		// Changing host clears the placeholder even though the new placeholder string is empty.
		w.proxySettings.form.host = "10.0.0.2"
		w.onProxyFieldEdited("host")
		tt.Frame()
		pwField, ok = tt.AccessByRole(ui.RoleTextField, locales.SettingsProxyPassword())
		if !ok {
			t.Fatal("missing password field after host change")
		}
		if pwField.Placeholder != "" {
			t.Fatalf("stale stored password placeholder remained after changing host: %q", pwField.Placeholder)
		}

		// Typing a password for proxy B, changing host to proxy C, and pressing Undo must not restore it.
		tt.ClickAt(pwField.Bounds.X+pwField.Bounds.W/2, pwField.Bounds.Y+pwField.Bounds.H/2)
		tt.Type("pw-for-bX")
		tt.Key(0, ui.KeyBackspace)
		if w.proxySettings.form.password != "pw-for-b" {
			t.Fatalf("typed password = %q, want pw-for-b", w.proxySettings.form.password)
		}
		w.proxySettings.form.host = "10.0.0.3"
		w.onProxyFieldEdited("host")
		tt.Frame()
		pwField, ok = tt.AccessByRole(ui.RoleTextField, locales.SettingsProxyPassword())
		if !ok {
			t.Fatal("missing password field after second host change")
		}
		tt.ClickAt(pwField.Bounds.X+pwField.Bounds.W/2, pwField.Bounds.Y+pwField.Bounds.H/2)
		tt.Key(ui.Cmd, ui.KeyZ)
		tt.Frame()
		if w.proxySettings.form.password != "" {
			t.Fatalf("undo after host change restored previous proxy's password: %q", w.proxySettings.form.password)
		}

		// PillsDisabled uses CursorDefault and rejects clicks when saving.
		modeSeg, ok := tt.AccessByRole(ui.RoleRadio, locales.SettingsProxyModeDirect())
		if !ok {
			t.Fatal("missing Direct mode segment")
		}
		cx, cy := modeSeg.Bounds.X+modeSeg.Bounds.W/2, modeSeg.Bounds.Y+modeSeg.Bounds.H/2
		tt.Move(cx, cy)
		if tt.Cursor() != ui.CursorPointer {
			t.Errorf("enabled pill cursor = %v, want CursorPointer", tt.Cursor())
		}
		w.proxySettings.saving = true
		tt.Frame()
		tt.Move(cx, cy)
		if tt.Cursor() != ui.CursorDefault {
			t.Errorf("disabled pill cursor = %v, want CursorDefault", tt.Cursor())
		}
		tt.ClickAt(cx, cy)
		if w.proxySettings.form.mode != settings.ProxyModeHTTP {
			t.Fatalf("disabled pill changed mode to %q", w.proxySettings.form.mode)
		}
		w.proxySettings.saving = false
	})
}

func TestProxySettingsStaleProbe(t *testing.T) {
	t.Run("editing draft cancels in-flight probe and discards late result", func(t *testing.T) {
		started := make(chan context.Context, 1)
		release := make(chan struct{})
		fake := &fakeProxyService{
			current: netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1},
			testFn: func(ctx context.Context, _ netproxy.Draft) (netproxy.ProbeResult, error) {
				started <- ctx
				<-release
				// Simulate a late response ignoring ctx cancellation.
				return netproxy.ProbeResult{Route: netproxy.RouteDirect, StatusCode: 200, Elapsed: 25 * time.Millisecond}, nil
			},
		}
		w, q := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.openSettingsPage()
		w.testProxySettings()

		if !w.proxySettings.probing {
			t.Fatal("expected probing=true after testProxySettings")
		}
		ctx := <-started
		// User edits the test URL while the probe is running.
		w.proxySettings.form.testURL = "https://example.org"
		w.onProxyFieldEdited("testURL")
		if w.proxySettings.probing {
			t.Fatal("editing draft should cancel and clear probing state")
		}
		if ctx.Err() != context.Canceled {
			t.Fatalf("expected probe context to be canceled, got %v", ctx.Err())
		}
		if w.proxySettings.status.kind != proxyStatusNone {
			t.Fatalf("editing draft should clear probe status, got %v", w.proxySettings.status.kind)
		}

		close(release)
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusNone {
			t.Fatalf("stale probe result polluted status: %v", w.proxySettings.status.kind)
		}
	})

	t.Run("closing settings tab discards late probe even after reopening", func(t *testing.T) {
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		fake := &fakeProxyService{
			current: netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1},
			testFn: func(context.Context, netproxy.Draft) (netproxy.ProbeResult, error) {
				started <- struct{}{}
				<-release
				return netproxy.ProbeResult{Route: netproxy.RouteManual, StatusCode: 204, Elapsed: 10 * time.Millisecond}, nil
			},
		}
		w, q := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.openSettingsPage()
		w.testProxySettings()
		<-started

		// Close settings tab and reopen before the old goroutine returns.
		w.dropTabs([]int{w.tabs[0].id})
		w.openSettingsPage()
		w.ensureProxySettingsDraft()

		close(release)
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusNone {
			t.Fatalf("stale probe result appeared after reopening settings: %v", w.proxySettings.status.kind)
		}
	})

	t.Run("snapshot conflict cancels in-flight probe and preserves conflict status", func(t *testing.T) {
		started := make(chan context.Context, 1)
		release := make(chan struct{})
		snap1 := netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1}
		snap2 := netproxy.Snapshot{
			Config:   settings.ProxyConfig{Mode: settings.ProxyModeDirect, Host: "127.0.0.1", Port: 7894, NoProxy: []string{"localhost"}, TestURL: "https://github.com"},
			Revision: 2,
		}
		fake := &fakeProxyService{
			current: snap1,
			testFn: func(ctx context.Context, _ netproxy.Draft) (netproxy.ProbeResult, error) {
				started <- ctx
				<-release
				// Late successful response arriving after conflict.
				return netproxy.ProbeResult{Route: netproxy.RouteManual, StatusCode: 200, Elapsed: 15 * time.Millisecond}, nil
			},
		}
		w, q := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.openSettingsPage()
		w.ensureProxySettingsDraft()

		// Edit draft and start probing.
		w.proxySettings.form.testURL = "https://example.org"
		w.onProxyFieldEdited("testURL")
		w.testProxySettings()
		ctx := <-started

		// Another window saves revision 2 while the probe is running.
		w.onProxySnapshot(snap2)
		if ctx.Err() != context.Canceled {
			t.Fatalf("expected conflict to cancel in-flight probe, got %v", ctx.Err())
		}
		if w.proxySettings.probing {
			t.Fatal("expected probing=false after conflict canceled probe")
		}
		if !w.proxySettings.conflict || w.proxySettings.status.kind != proxyStatusConflict {
			t.Fatalf("expected conflict status, got conflict=%v kind=%v", w.proxySettings.conflict, w.proxySettings.status.kind)
		}

		// Late probe response must not overwrite the conflict status.
		close(release)
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusConflict || w.proxySettings.status.text() != locales.SettingsProxySaveConflict() {
			t.Fatalf("late probe result overwrote conflict status: kind=%v", w.proxySettings.status.kind)
		}
	})

	t.Run("probe result and error classification never leaks raw error text", func(t *testing.T) {
		w, _ := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = &fakeProxyService{
			current: netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1},
		}
		w.ensureProxySettingsDraft()
		s := &w.proxySettings

		// Success routes.
		for _, tc := range []struct {
			route netproxy.Route
			label string
			code  int
		}{
			{netproxy.RouteDirect, locales.SettingsProxyRouteDirect(), 200},
			{netproxy.RouteBypass, locales.SettingsProxyRouteBypass(), 204},
			{netproxy.RouteSystem, locales.SettingsProxyRouteSystem(), 302},
			{netproxy.RouteManual, locales.SettingsProxyRouteManual(), 301},
		} {
			w.applyProxyProbeResult(netproxy.ProbeResult{Route: tc.route, StatusCode: tc.code, Elapsed: 42 * time.Millisecond}, nil)
			if s.status.kind != proxyStatusTestSuccess {
				t.Fatalf("route %s status kind = %v, want test success", tc.route, s.status.kind)
			}
			want := locales.SettingsProxyTestSucceeded(tc.label, tc.code, 42)
			if got := s.status.text(); got != want {
				t.Errorf("route %s text = %q, want %q", tc.route, got, want)
			}
		}

		// Visible field errors are placed on the field and cleared on edit.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		s.form.auth = true
		for _, field := range []string{"mode", "host", "port", "username", "password", "noProxy", "testURL"} {
			w.applyProxyProbeResult(netproxy.ProbeResult{}, &netproxy.Error{Kind: netproxy.KindConfig, Field: field})
			if !s.hasFieldError(field) {
				t.Fatalf("expected field error on %q", field)
			}
			if s.status.kind != proxyStatusNone {
				t.Errorf("visible field error %q should not set action status: %v", field, s.status.kind)
			}
			w.onProxyFieldEdited(field)
			if s.hasFieldError(field) {
				t.Errorf("editing field %q did not clear its error", field)
			}
		}

		// Hidden field error falls back to action status so it is not silently lost.
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeDirect)
		w.onProxyModeChanged()
		w.applyProxyProbeResult(netproxy.ProbeResult{}, &netproxy.Error{Kind: netproxy.KindConfig, Field: "host"})
		if s.status.kind != proxyStatusTestError || s.status.text() != locales.SettingsProxyInvalidHost() {
			t.Fatalf("hidden host error status = (%v, %q), want invalid host error", s.status.kind, s.status.text())
		}

		// Sanitized probe error classes.
		for _, tc := range []struct {
			name     string
			err      error
			wantKind proxyStatusKind
			wantText string
		}{
			{"timeout", &netproxy.Error{Kind: netproxy.KindTimeout}, proxyStatusTestError, locales.SettingsProxyTestTimeout()},
			{"deadline", context.DeadlineExceeded, proxyStatusTestError, locales.SettingsProxyTestTimeout()},
			{"auth", &netproxy.Error{Kind: netproxy.KindAuth, StatusCode: 407}, proxyStatusTestError, locales.SettingsProxyTestAuthFailed()},
			{"http401", &netproxy.Error{Kind: netproxy.KindHTTPStatus, StatusCode: 401}, proxyStatusTestError, locales.SettingsProxyTestHTTPStatus(401)},
			{"http500", &netproxy.Error{Kind: netproxy.KindHTTPStatus, StatusCode: 500}, proxyStatusTestError, locales.SettingsProxyTestHTTPStatus(500)},
			{"dns", &netproxy.Error{Kind: netproxy.KindDNS}, proxyStatusTestError, locales.SettingsProxyTestDNSFailed()},
			{"tcp", &netproxy.Error{Kind: netproxy.KindTCP}, proxyStatusTestError, locales.SettingsProxyTestTCPFailed()},
			{"tls", &netproxy.Error{Kind: netproxy.KindTLS}, proxyStatusTestError, locales.SettingsProxyTestTLSFailed()},
			{"network", &netproxy.Error{Kind: netproxy.KindNetwork}, proxyStatusTestError, locales.SettingsProxyTestFailed()},
			{"credUnavailable", &netproxy.Error{Kind: netproxy.KindCredentialUnavailable}, proxyStatusTestError, locales.SettingsProxyCredentialUnavailable()},
			{"credMissing", &netproxy.Error{Kind: netproxy.KindCredentialMissing}, proxyStatusTestError, locales.SettingsProxyCredentialMissing()},
			{"conflict", &netproxy.Error{Kind: netproxy.KindConflict}, proxyStatusConflict, locales.SettingsProxySaveConflict()},
			{"rawSecretError", errors.New("http://secretuser:secretpass@internal.host/path"), proxyStatusTestError, locales.SettingsProxyTestFailed()},
		} {
			s.conflict = false
			w.applyProxyProbeResult(netproxy.ProbeResult{}, tc.err)
			if s.status.kind != tc.wantKind {
				t.Errorf("%s: status kind = %v, want %v", tc.name, s.status.kind, tc.wantKind)
			}
			got := s.status.text()
			if got != tc.wantText {
				t.Errorf("%s: status text = %q, want %q", tc.name, got, tc.wantText)
			}
			if strings.Contains(got, "secretpass") || strings.Contains(got, "internal.host") {
				t.Errorf("%s: leaked raw error details in %q", tc.name, got)
			}
		}
	})
}

func TestProxySettingsSaveResult(t *testing.T) {
	t.Run("save failure preserves draft and password, then retry succeeds and clears password", func(t *testing.T) {
		dir := t.TempDir()
		settingsPath := SettingsPath(dir)
		const initialJSONC = "{\n  // keep comment\n  \"editor.tabSize\": 2,\n  \"unknown.key\": \"kept\"\n}\n"
		if err := os.WriteFile(settingsPath, []byte(initialJSONC), 0o600); err != nil {
			t.Fatal(err)
		}
		secrets := newMemoryProxySecrets()
		secrets.setErr = errors.New("keychain locked")
		svc, err := netproxy.New(netproxy.Options{
			Path:    settingsPath,
			Secrets: secrets,
		})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}

		w, q := newProxyTestWorkbench(t, svc, dir)
		w.watchProxy()
		q.runOne(t) // initial OnChange snapshot
		w.openSettingsPage()
		w.ensureProxySettingsDraft()

		s := &w.proxySettings
		s.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		s.form.host = "127.0.0.1"
		s.form.port = "8888"
		s.form.auth = true
		s.form.username = "bob"
		s.form.password = "top-secret-password"
		w.onProxyFieldEdited("password")
		s.form.noProxy = "localhost,127.0.0.1,::1,corp.example"
		s.form.terminal = true
		s.form.testURL = "https://example.com/health"
		w.onProxyFieldEdited("testURL")

		// Attempt 1: credential store rejects write; draft and password stay intact.
		w.saveProxySettings()
		if !s.saving {
			t.Fatal("expected saving=true while Save is running")
		}
		q.runOne(t)
		if s.saving {
			t.Fatal("expected saving=false after Save completes")
		}
		if s.status.kind != proxyStatusSaveError || s.status.text() != locales.SettingsProxyCredentialUnavailable() {
			t.Fatalf("unexpected credential failure status: kind=%v text=%q", s.status.kind, s.status.text())
		}
		if s.form.password != "top-secret-password" || s.form.port != "8888" || !s.dirty() {
			t.Fatalf("save failure lost draft state: port=%q pwLen=%d dirty=%v", s.form.port, len(s.form.password), s.dirty())
		}
		if w.set.Proxy.Mode != settings.ProxyModeSystem {
			t.Fatalf("failed save mutated effective settings: %+v", w.set.Proxy)
		}

		// Attempt 2: unlock credential store and retry save.
		secrets.mu.Lock()
		secrets.setErr = nil
		secrets.mu.Unlock()
		w.saveProxySettings()
		// Drain both OnChange (delivered before Save returns) and Save completion callback.
		q.runOne(t)
		q.runOne(t)
		q.drain()

		if s.saving {
			t.Fatal("expected saving=false after retry")
		}
		if s.conflict {
			t.Fatal("self OnChange during Save must not be misclassified as a conflict")
		}
		if s.status.kind != proxyStatusSaved || s.status.text() != locales.SettingsProxySaved() {
			t.Fatalf("unexpected saved status: kind=%v text=%q", s.status.kind, s.status.text())
		}
		if s.form.password != "" {
			t.Fatal("temporary draft password must be cleared after successful save")
		}
		if s.dirty() {
			t.Fatal("draft should be clean right after successful save")
		}
		if !s.hasStoredPassword() {
			t.Fatal("saved authenticated proxy should show stored password placeholder")
		}
		if w.set.Proxy.Mode != settings.ProxyModeHTTP || w.set.Proxy.Port != 8888 || w.set.Proxy.Username != "bob" || !w.set.Proxy.Terminal {
			t.Fatalf("effective proxy not updated: %+v", w.set.Proxy)
		}

		// Verify settings.json preserved comments & unknown keys and never contains the password.
		raw, err := os.ReadFile(settingsPath)
		if err != nil {
			t.Fatal(err)
		}
		content := string(raw)
		if strings.Contains(content, "top-secret-password") {
			t.Fatal("settings.json leaked proxy password")
		}
		for _, want := range []string{"// keep comment", `"editor.tabSize": 2`, `"unknown.key": "kept"`, `"credentialRef"`} {
			if !strings.Contains(content, want) {
				t.Errorf("settings.json missing %q:\n%s", want, content)
			}
		}

		// Reopen in a fresh window: public fields restore, password stays empty, stored password works for Test.
		w2, _ := newProxyTestWorkbench(t, svc, dir)
		w2.ensureProxySettingsDraft()
		if w2.proxySettings.form.mode != settings.ProxyModeHTTP ||
			w2.proxySettings.form.port != "8888" ||
			w2.proxySettings.form.username != "bob" ||
			w2.proxySettings.form.password != "" ||
			!w2.proxySettings.hasStoredPassword() {
			t.Fatalf("reopened window draft mismatch: %+v hasStored=%v", w2.proxySettings.form, w2.proxySettings.hasStoredPassword())
		}
	})

	t.Run("old credential cleanup failure shows warning while accepting save", func(t *testing.T) {
		dir := t.TempDir()
		secrets := newMemoryProxySecrets()
		svc, err := netproxy.New(netproxy.Options{
			Path:    SettingsPath(dir),
			Secrets: secrets,
		})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}
		if _, err := svc.Save(context.Background(), netproxy.Draft{
			Config: settings.ProxyConfig{
				Mode:     settings.ProxyModeHTTP,
				Host:     "127.0.0.1",
				Port:     7894,
				Auth:     true,
				Username: "alice",
				NoProxy:  []string{"localhost"},
				TestURL:  "https://github.com",
			},
			BaseRevision: svc.Current().Revision,
			Password:     []byte("old-pass"),
		}); err != nil {
			t.Fatalf("seed Save: %v", err)
		}
		secrets.mu.Lock()
		secrets.deleteErr = errors.New("keychain delete failed")
		secrets.mu.Unlock()

		w, q := newProxyTestWorkbench(t, svc, dir)
		w.watchProxy()
		q.runOne(t)
		w.openSettingsPage()
		w.ensureProxySettingsDraft()

		// Disable auth and save; service commits but cannot delete the old secret.
		w.proxySettings.form.auth = false
		w.onProxyAuthChanged()
		w.saveProxySettings()
		q.runOne(t)
		q.runOne(t)
		q.drain()

		s := &w.proxySettings
		if s.status.kind != proxyStatusWarning || s.status.text() != locales.SettingsProxyCredentialCleanupFailed() {
			t.Fatalf("expected cleanup warning, got kind=%v text=%q", s.status.kind, s.status.text())
		}
		if s.dirty() || s.form.auth {
			t.Fatalf("accepted save with cleanup warning should advance baseline: dirty=%v auth=%v", s.dirty(), s.form.auth)
		}
	})

	t.Run("commit warning still accepts save and clears password", func(t *testing.T) {
		snap1 := netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1}
		snap2 := netproxy.Snapshot{
			Config: settings.ProxyConfig{
				Mode: settings.ProxyModeSOCKS5, Host: "127.0.0.1", Port: 1080,
				Auth: true, Username: "u", CredentialRef: strings.Repeat("a", 32),
				NoProxy: []string{"localhost"}, TestURL: "https://github.com",
			},
			Revision: 2,
		}
		fake := &fakeProxyService{
			current: snap1,
			saveFn: func(context.Context, netproxy.Draft) (netproxy.Snapshot, error) {
				return snap2, &netproxy.Error{Kind: netproxy.KindCommitWarning}
			},
		}
		w, q := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.ensureProxySettingsDraft()
		w.proxySettings.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeSOCKS5)
		w.onProxyModeChanged()
		w.proxySettings.form.port = "1080"
		w.proxySettings.form.auth = true
		w.proxySettings.form.username = "u"
		w.proxySettings.form.password = "pw"
		w.onProxyFieldEdited("password")

		w.saveProxySettings()
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusSaved || w.proxySettings.form.password != "" || w.proxySettings.dirty() {
			t.Fatalf("commit warning handling mismatch: kind=%v pw=%q dirty=%v",
				w.proxySettings.status.kind, w.proxySettings.form.password, w.proxySettings.dirty())
		}
	})

	t.Run("two windows conflict and preserve proxy across normal settings save", func(t *testing.T) {
		dir := t.TempDir()
		settingsPath := SettingsPath(dir)
		secrets := newMemoryProxySecrets()
		svc, err := netproxy.New(netproxy.Options{
			Path:    settingsPath,
			Secrets: secrets,
		})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}

		w1, q1 := newProxyTestWorkbench(t, svc, dir)
		w2, q2 := newProxyTestWorkbench(t, svc, dir)
		w1.watchProxy()
		w2.watchProxy()
		q1.runOne(t)
		q2.runOne(t)

		w1.openSettingsPage()
		w2.openSettingsPage()
		w1.ensureProxySettingsDraft()
		w2.ensureProxySettingsDraft()

		// Window 2 starts editing its own proxy draft.
		w2.proxySettings.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeSOCKS5)
		w2.onProxyModeChanged()
		w2.proxySettings.form.host = "10.0.0.2"
		w2.proxySettings.form.port = "1080"
		w2.onProxyFieldEdited("port")

		// Window 1 saves a different proxy config.
		w1.proxySettings.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w1.onProxyModeChanged()
		w1.proxySettings.form.host = "127.0.0.1"
		w1.proxySettings.form.port = "8080"
		w1.onProxyFieldEdited("port")
		w1.saveProxySettings()
		q1.runOne(t)
		q1.runOne(t)
		q1.drain()

		// Window 2 receives OnChange and marks conflict while keeping its draft.
		q2.runOne(t)
		if !w2.proxySettings.conflict || w2.proxySettings.form.host != "10.0.0.2" {
			t.Fatalf("window 2 conflict state wrong: conflict=%v host=%q", w2.proxySettings.conflict, w2.proxySettings.form.host)
		}

		// Attempting to save window 2's stale draft reports conflict and keeps draft.
		w2.saveProxySettings()
		q2.runOne(t)
		if w2.proxySettings.status.kind != proxyStatusConflict || w2.proxySettings.form.host != "10.0.0.2" {
			t.Fatalf("stale save did not preserve conflict and draft: kind=%v host=%q",
				w2.proxySettings.status.kind, w2.proxySettings.form.host)
		}

		// Window 2 saves a normal setting; disk keeps window 1's proxy config.
		w2.set.EditorTabSize = 8
		w2.commitSettings()
		q2.runOne(t)
		loaded, warnings, err := settings.Load(settingsPath)
		if err != nil || len(warnings) > 0 {
			t.Fatalf("settings.Load after normal save: warnings=%v err=%v", warnings, err)
		}
		if loaded.EditorTabSize != 8 {
			t.Errorf("EditorTabSize = %d, want 8", loaded.EditorTabSize)
		}
		if loaded.Proxy.Mode != settings.ProxyModeHTTP || loaded.Proxy.Port != 8080 {
			t.Fatalf("normal settings save clobbered proxy: %+v", loaded.Proxy)
		}

		// Closing and reopening Settings in window 2 loads window 1's latest proxy config.
		w2.dropTabs([]int{w2.tabs[0].id})
		w2.openSettingsPage()
		w2.ensureProxySettingsDraft()
		if w2.proxySettings.conflict || w2.proxySettings.form.mode != settings.ProxyModeHTTP || w2.proxySettings.form.port != "8080" {
			t.Fatalf("reopened window 2 did not load latest snapshot: conflict=%v form=%+v",
				w2.proxySettings.conflict, w2.proxySettings.form)
		}
	})

	t.Run("failed probe still allows saving and save cancels running probe", func(t *testing.T) {
		probeStarted := make(chan context.Context, 1)
		probeRelease := make(chan struct{})
		snap1 := netproxy.Snapshot{Config: settings.Defaults().Proxy, Revision: 1}
		snap2 := netproxy.Snapshot{
			Config:   settings.ProxyConfig{Mode: settings.ProxyModeHTTP, Host: "127.0.0.1", Port: 7899, NoProxy: []string{"localhost", "127.0.0.1", "::1"}, TestURL: "https://github.com"},
			Revision: 2,
		}
		fake := &fakeProxyService{
			current: snap1,
			testFn: func(ctx context.Context, _ netproxy.Draft) (netproxy.ProbeResult, error) {
				probeStarted <- ctx
				<-probeRelease
				return netproxy.ProbeResult{}, &netproxy.Error{Kind: netproxy.KindTCP}
			},
			saveFn: func(context.Context, netproxy.Draft) (netproxy.Snapshot, error) {
				return snap2, nil
			},
		}
		w, q := newProxyTestWorkbench(t, nil, "")
		w.proxySettings.service = fake
		w.ensureProxySettingsDraft()

		w.proxySettings.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeHTTP)
		w.onProxyModeChanged()
		w.proxySettings.form.port = "7899"
		w.onProxyFieldEdited("port")

		// Start probe, let it fail, then save anyway.
		w.testProxySettings()
		<-probeStarted
		close(probeRelease)
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusTestError {
			t.Fatalf("expected test error status, got %v", w.proxySettings.status.kind)
		}

		// Start a second probe and immediately click Save before it finishes.
		probeRelease2 := make(chan struct{})
		fake.mu.Lock()
		fake.testFn = func(ctx context.Context, _ netproxy.Draft) (netproxy.ProbeResult, error) {
			probeStarted <- ctx
			<-probeRelease2
			return netproxy.ProbeResult{}, &netproxy.Error{Kind: netproxy.KindTCP}
		}
		fake.mu.Unlock()

		w.testProxySettings()
		probeCtx := <-probeStarted
		w.saveProxySettings()
		if probeCtx.Err() != context.Canceled {
			t.Fatalf("starting Save should cancel running probe, got %v", probeCtx.Err())
		}
		close(probeRelease2)
		q.runOne(t)
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusSaved {
			t.Fatalf("expected saved status after probe cancellation, got %v", w.proxySettings.status.kind)
		}
	})

	t.Run("malformed settings.json fails save cleanly and succeeds after repair", func(t *testing.T) {
		dir := t.TempDir()
		settingsPath := filepath.Join(dir, settingsFile)
		if err := os.WriteFile(settingsPath, []byte(`{"network.proxy": {"mode": "http"`), 0o600); err != nil {
			t.Fatal(err)
		}
		svc, _ := netproxy.New(netproxy.Options{Path: settingsPath})
		w, q := newProxyTestWorkbench(t, svc, dir)
		w.openSettingsPage()
		w.ensureProxySettingsDraft()

		w.proxySettings.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeDirect)
		w.onProxyModeChanged()
		w.saveProxySettings()
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusSaveError || w.proxySettings.status.text() != locales.SettingsProxySaveFailed() {
			t.Fatalf("malformed file save status = (%v, %q), want save failed", w.proxySettings.status.kind, w.proxySettings.status.text())
		}
		if w.proxySettings.form.mode != settings.ProxyModeDirect {
			t.Fatal("failed save on malformed file lost draft")
		}

		// Repair file, reload service, reopen settings, and save succeeds.
		if err := os.WriteFile(settingsPath, []byte(`{"editor.tabSize": 4}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := svc.Reload(context.Background()); err != nil {
			t.Fatalf("Reload after repair: %v", err)
		}
		w.dropTabs([]int{w.tabs[0].id})
		w.openSettingsPage()
		w.ensureProxySettingsDraft()
		w.proxySettings.form.modeIndex = slices.Index(proxyModes[:], settings.ProxyModeDirect)
		w.onProxyModeChanged()
		w.saveProxySettings()
		q.runOne(t)
		if w.proxySettings.status.kind != proxyStatusSaved {
			t.Fatalf("retry save after repair status = %v, want saved", w.proxySettings.status.kind)
		}
	})

	t.Run("undo after save keeps draft password empty", func(t *testing.T) {
		dir := t.TempDir()
		secrets := newMemoryProxySecrets()
		svc, err := netproxy.New(netproxy.Options{Path: SettingsPath(dir), Secrets: secrets})
		if err != nil {
			t.Fatalf("netproxy.New: %v", err)
		}
		w, q := newProxyTestWorkbench(t, svc, dir)
		w.watchProxy()
		q.runOne(t)
		w.page.cat = catProxy
		w.openSettingsPage()

		const viewportHeight = 700
		tt := ui.NewTester(w.View, 1100, viewportHeight)
		tt.Frame()

		// Switch to HTTP, enable auth, fill username, and type+backspace a password to record undo history.
		if err := tt.Click(locales.SettingsProxyModeHTTP()); err != nil {
			t.Fatalf("click HTTP mode: %v", err)
		}
		authSw, ok := tt.AccessByRole(ui.RoleSwitch, locales.SettingsProxyAuth())
		if !ok {
			t.Fatal("missing auth switch")
		}
		tt.ClickAt(authSw.Bounds.X+authSw.Bounds.W/2, authSw.Bounds.Y+authSw.Bounds.H/2)

		userField, ok := tt.AccessByRole(ui.RoleTextField, locales.SettingsProxyUsername())
		if !ok {
			t.Fatal("missing username field")
		}
		tt.ClickAt(userField.Bounds.X+userField.Bounds.W/2, userField.Bounds.Y+userField.Bounds.H/2)
		tt.Type("alice")

		pwField, ok := tt.AccessByRole(ui.RoleTextField, locales.SettingsProxyPassword())
		if !ok {
			t.Fatal("missing password field")
		}
		scrollX := pwField.Bounds.X + pwField.Bounds.W/2
		scrollY := pwField.Bounds.Y + pwField.Bounds.H/2
		tt.ClickAt(scrollX, scrollY)
		tt.Type("s3cr3tX")
		tt.Key(0, ui.KeyBackspace)
		if w.proxySettings.form.password != "s3cr3t" {
			t.Fatalf("typed password = %q, want s3cr3t", w.proxySettings.form.password)
		}
		genBeforeSave := w.proxySettings.passwordKeyGen

		// Scroll the settings pane to the actions before clicking Save.
		tt.Scroll(scrollX, scrollY, 0, viewportHeight)
		if err := tt.Click(locales.SettingsProxySave()); err != nil {
			t.Fatalf("click Save: %v", err)
		}
		q.runOne(t)
		q.runOne(t)
		q.drain()
		tt.Frame()

		if w.proxySettings.status.kind != proxyStatusSaved {
			t.Fatalf("save status = %v, want saved", w.proxySettings.status.kind)
		}
		if w.proxySettings.form.password != "" {
			t.Fatalf("draft password after save = %q, want empty", w.proxySettings.form.password)
		}
		if w.proxySettings.passwordKeyGen <= genBeforeSave {
			t.Fatalf("password key generation did not advance on save: %d -> %d", genBeforeSave, w.proxySettings.passwordKeyGen)
		}

		// Focus the recreated password field and press Undo (Cmd/Ctrl+Z): password must stay empty.
		tt.Scroll(scrollX, scrollY, 0, -viewportHeight)
		pwField, ok = tt.AccessByRole(ui.RoleTextField, locales.SettingsProxyPassword())
		if !ok {
			t.Fatal("missing password field after save")
		}
		tt.ClickAt(pwField.Bounds.X+pwField.Bounds.W/2, pwField.Bounds.Y+pwField.Bounds.H/2)
		if !tt.Focused(locales.SettingsProxyPassword()) {
			t.Fatal("password field did not receive focus after save")
		}
		tt.Key(ui.Cmd, ui.KeyZ)
		tt.Frame()
		if w.proxySettings.form.password != "" {
			t.Fatalf("undo after save restored password: %q", w.proxySettings.form.password)
		}
		if w.proxySettings.dirty() {
			t.Fatal("undo after save should not mark draft dirty")
		}
	})
}
