package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/colortheme"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestThemeFromSchemeMatchesHuncrow(t *testing.T) {
	reg := colortheme.NewRegistry(nil)

	lightRes := reg.Resolve(colortheme.DefaultID, colortheme.ModeLight, false, nil)
	gotLight := theme.FromScheme(lightRes.Scheme)
	if gotLight != theme.Light {
		t.Errorf("FromScheme(huncrow light) != theme.Light\ngot:  %+v\nwant: %+v", gotLight, theme.Light)
	}

	darkRes := reg.Resolve(colortheme.DefaultID, colortheme.ModeDark, true, nil)
	gotDark := theme.FromScheme(darkRes.Scheme)
	if gotDark != theme.Dark {
		t.Errorf("FromScheme(huncrow dark) != theme.Dark\ngot:  %+v\nwant: %+v", gotDark, theme.Dark)
	}

	// Custom ANSI colors flow through theme.Terminal, while zero ANSI falls back.
	dracula := theme.FromScheme(reg.Resolve("dracula", colortheme.ModeDark, true, nil).Scheme)
	tt := theme.Terminal(&dracula)
	if tt.Palette != [16]ui.Color(dracula.ANSI) {
		t.Errorf("theme.Terminal did not preserve custom ANSI palette")
	}
	if tt.Background != dracula.Base || tt.Foreground != dracula.Text || tt.Cursor != dracula.Accent {
		t.Errorf("theme.Terminal core colors mismatch: got bg=%v fg=%v cur=%v", tt.Background, tt.Foreground, tt.Cursor)
	}

	zeroANSI := theme.Dark
	zeroANSI.ANSI = theme.ANSI{}
	fallbackTT := theme.Terminal(&zeroANSI)
	if fallbackTT.Palette != [16]ui.Color(theme.DarkANSI) {
		t.Errorf("theme.Terminal with zero ANSI did not fall back to DarkANSI")
	}
}

func TestThemeApplyResolutionAndCustomizations(t *testing.T) {
	w := New(Options{})

	runApply := func(sysDark bool) (got *theme.Palette, of *theme.Palette) {
		var base *ui.Theme
		if sysDark {
			base = ui.DarkTheme()
		} else {
			base = ui.LightTheme()
		}
		tester := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(base)
			got = w.applyTheme(c)
			of = theme.Of(c)
		}, 800, 600)
		tester.Frame()
		return got, of
	}

	// 1. Default dual-mode theme follows ModeSystem (light & dark).
	w.mode = theme.ModeSystem
	w.set.ColorTheme = colortheme.DefaultID
	palLight, ofLight := runApply(false)
	if palLight.Dark || *palLight != theme.Light {
		t.Fatalf("ModeSystem+sysLight resolved Dark=%v, Base=%v; want Huncrow Light", palLight.Dark, palLight.Base)
	}
	if *ofLight != *palLight {
		t.Fatalf("theme.Of did not match applied palette")
	}
	palDark, ofDark := runApply(true)
	if !palDark.Dark || *palDark != theme.Dark {
		t.Fatalf("ModeSystem+sysDark resolved Dark=%v, Base=%v; want Huncrow Dark", palDark.Dark, palDark.Base)
	}
	if *ofDark != *palDark {
		t.Fatalf("theme.Of did not match applied dark palette")
	}

	// 2. Dual-mode explicit Light / Dark overrides system.
	w.mode = theme.ModeDark
	palForcedDark, _ := runApply(false)
	if !palForcedDark.Dark {
		t.Fatalf("ModeDark on dual theme should resolve dark")
	}
	w.mode = theme.ModeLight
	palForcedLight, _ := runApply(true)
	if palForcedLight.Dark {
		t.Fatalf("ModeLight on dual theme should resolve light")
	}

	// 3. Dark-only theme (Dracula) forces Dark even in ModeLight + light system.
	w.set.ColorTheme = "dracula"
	w.mode = theme.ModeLight
	draculaPal, draculaOf := runApply(false)
	if !draculaPal.Dark {
		t.Fatalf("Dracula should force Dark=true even in ModeLight")
	}
	if *draculaOf != *draculaPal {
		t.Fatalf("theme.Of should return Dracula palette after ApplyPalette")
	}
	resDrac, _ := w.resolveTheme(false)
	if src := desiredThemeSource(resDrac, theme.ModeLight); src != mygo.ThemeDark {
		t.Fatalf("desiredThemeSource(dracula) = %v; want ThemeDark", src)
	}

	// 4. Light-only theme (Quiet Light) forces Light even in ModeDark + dark system.
	w.set.ColorTheme = "quiet-light"
	w.mode = theme.ModeDark
	qlPal, qlOf := runApply(true)
	if qlPal.Dark {
		t.Fatalf("Quiet Light should force Dark=false even in ModeDark")
	}
	if *qlOf != *qlPal {
		t.Fatalf("theme.Of should return Quiet Light palette after ApplyPalette")
	}
	resQL, _ := w.resolveTheme(true)
	if src := desiredThemeSource(resQL, theme.ModeDark); src != mygo.ThemeLight {
		t.Fatalf("desiredThemeSource(quiet-light) = %v; want ThemeLight", src)
	}

	// 5. workbench.colorCustomizations overrides apply immediately.
	w.set.ColorTheme = "tokyo-night"
	w.mode = theme.ModeDark
	w.set.ColorCustomizations = map[string]string{
		"accent":            "#ff00aa",
		"editor.background": "#101112",
	}
	customPal, customOf := runApply(true)
	wantAccent := ui.Hex("#ff00aa")
	wantBase := ui.Hex("#101112")
	if customPal.Accent != wantAccent || customPal.Base != wantBase {
		t.Fatalf("customizations not applied: accent=%v base=%v", customPal.Accent, customPal.Base)
	}
	if customOf.Accent != wantAccent || customOf.Base != wantBase {
		t.Fatalf("theme.Of did not reflect customizations: accent=%v base=%v", customOf.Accent, customOf.Base)
	}
}

func TestThemeEditorTerminalMarkdownUpdate(t *testing.T) {
	w := New(Options{})
	w.mode = theme.ModeDark
	w.set.ColorTheme = colortheme.DefaultID

	_, p1 := w.resolveTheme(true)
	ed1 := w.editorTheme(p1)
	ed1Again := w.editorTheme(p1)
	if ed1 != ed1Again {
		t.Fatalf("editorTheme should reuse cached pointer for unchanged palette")
	}
	tm1 := w.terminalTheme(p1)
	tm1Again := w.terminalTheme(p1)
	if tm1 != tm1Again {
		t.Fatalf("terminalTheme should reuse cached pointer for unchanged palette")
	}
	md1 := w.markdownTheme(p1)
	md1Again := w.markdownTheme(p1)
	if md1 != md1Again {
		t.Fatalf("markdownTheme should reuse cached pointer for unchanged palette")
	}

	// Switch to Dracula (still Dark=true, so Dark bool alone wouldn't catch it!).
	w.setColorTheme("dracula")
	_, p2 := w.resolveTheme(true)
	ed2 := w.editorTheme(p2)
	tm2 := w.terminalTheme(p2)
	md2 := w.markdownTheme(p2)

	if ed2 == ed1 || ed2.Background != p2.Base {
		t.Fatalf("editorTheme did not update on theme switch: bg=%v want=%v", ed2.Background, p2.Base)
	}
	if tm2 == tm1 || tm2.Background != p2.Base || tm2.Palette != [16]ui.Color(p2.ANSI) {
		t.Fatalf("terminalTheme did not update on theme switch: bg=%v want=%v", tm2.Background, p2.Base)
	}
	if md2 == md1 || md2.CodeBlockBackground != p2.Chrome || md2.Link != p2.AccentText {
		t.Fatalf("markdownTheme did not update on theme switch: codeBg=%v want=%v", md2.CodeBlockBackground, p2.Chrome)
	}
}

func TestThemeCloneSettingsAndFiltering(t *testing.T) {
	s := settings.Defaults()
	s.ColorCustomizations = map[string]string{"accent": "#112233"}
	cloned := cloneSettings(s)
	cloned.ColorCustomizations["accent"] = "#445566"
	if s.ColorCustomizations["accent"] != "#112233" {
		t.Fatalf("cloneSettings aliased ColorCustomizations")
	}

	userTheme := colortheme.Theme{
		ID:       "my-custom",
		Name:     "My Custom",
		Source:   "custom",
		Kind:     colortheme.KindDark,
		Dark:     colortheme.Builtin()[0].Dark,
		FilePath: "/tmp/themes/my-custom.json",
	}
	reg := colortheme.NewRegistry([]colortheme.Theme{userTheme})
	all := reg.List()

	if len(filterThemes(all, themeFilterAll)) != len(all) {
		t.Errorf("themeFilterAll dropped themes")
	}
	for _, th := range filterThemes(all, themeFilterDual) {
		if th.Kind != colortheme.KindDual {
			t.Errorf("themeFilterDual returned non-dual %q", th.ID)
		}
	}
	for _, th := range filterThemes(all, themeFilterDark) {
		if th.Kind != colortheme.KindDark {
			t.Errorf("themeFilterDark returned non-dark %q", th.ID)
		}
	}
	for _, th := range filterThemes(all, themeFilterLight) {
		if th.Kind != colortheme.KindLight {
			t.Errorf("themeFilterLight returned non-light %q", th.ID)
		}
	}
	custom := filterThemes(all, themeFilterCustom)
	if len(custom) != 1 || custom[0].ID != "my-custom" {
		t.Errorf("themeFilterCustom = %+v; want [my-custom]", custom)
	}

	// Verify omnibar picker items helper.
	w := New(Options{})
	w.themes.reg = reg
	w.set.ColorTheme = "dracula"
	items := w.themePickerOmniItems("drac")
	if len(items) == 0 || items[0].title != "Dracula" || !items[0].on {
		t.Fatalf("themePickerOmniItems(drac) = %+v; want active Dracula first", items)
	}
	allItems := w.themePickerOmniItems("")
	if len(allItems) != len(all) {
		t.Fatalf("themePickerOmniItems('') count = %d; want %d", len(allItems), len(all))
	}
}

func TestThemeGalleryViewBuildsCleanly(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	w.page.cat = catAppearance

	for _, dark := range []bool{false, true} {
		if dark {
			w.mode = theme.ModeDark
		} else {
			w.mode = theme.ModeLight
		}
		for _, cat := range []int{themeFilterAll, themeFilterDual, themeFilterDark, themeFilterLight, themeFilterCustom} {
			w.themes.filterCat = cat
			tester := ui.NewTester(func(c *ui.Context) {
				p := w.applyTheme(c)
				w.settingsView(c, p)
			}, 1000, 720)
			tester.Frame()
			tester.Frame()
		}
	}
}

func waitThemeUpdate(t *testing.T, ch <-chan func()) {
	t.Helper()
	select {
	case fn := <-ch:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for theme async update")
	}
}

func TestThemeImportProxySnapshot(t *testing.T) {
	started, resume := make(chan struct{}, 1), make(chan struct{})
	oldProxy := themeImportTestProxy(t, "old", "#112233", func(ctx context.Context) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
		}
		select {
		case <-resume:
		case <-ctx.Done():
		}
	})
	newProxy := themeImportTestProxy(t, "new", "#445566", nil)
	dir := t.TempDir()
	service, err := netproxy.New(netproxy.Options{
		Path: SettingsPath(dir),
		Environment: func(context.Context) ([]string, error) {
			return []string{"http_proxy=" + oldProxy.String()}, nil
		},
		SystemProxy: func(*http.Request) (*url.URL, error) {
			return nil, fmt.Errorf("test system proxy must use the fixture environment")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, firstUpdates := themeImportTestWindow(t, dir, service)
	second, secondUpdates := themeImportTestWindow(t, dir, service)
	// The unspecified local address avoids external DNS even if proxy routing fails.
	const source = "http://0.0.0.0:1/start.json"
	first.importThemeFromURL(source)
	select {
	case <-started:
	case complete := <-firstUpdates:
		complete()
		t.Fatalf("import finished before contacting the old proxy: %s", first.themes.importErr)
	case <-time.After(5 * time.Second):
		t.Fatal("import did not reach the old proxy")
	}
	current := service.Current()
	current.Config.Mode = settings.ProxyModeHTTP
	current.Config.Host = newProxy.Hostname()
	current.Config.Port, err = strconv.Atoi(newProxy.Port())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Save(t.Context(), netproxy.Draft{Config: current.Config, BaseRevision: current.Revision}); err != nil {
		t.Fatal(err)
	}
	close(resume)
	checkThemeImport(t, first, firstUpdates, "old", "#112233")
	second.importThemeFromURL(source)
	checkThemeImport(t, second, secondUpdates, "new", "#445566")
}

func TestThemeImportProxyError(t *testing.T) {
	dir := t.TempDir()
	proxy := &netproxy.Snapshot{}
	const invalid = "invalid-source"
	if _, err := fetchThemeFromURL(t.Context(), invalid, dir, proxy); err == nil || !strings.Contains(err.Error(), "invalid theme extension ID") {
		t.Fatalf("invalid source error = %v, want an invalid extension ID", err)
	}
	_, err := fetchThemeFromURL(t.Context(), "valid.source", dir, proxy)
	var got *netproxy.Error
	if !errors.As(err, &got) || got.Kind != netproxy.KindConfig {
		t.Fatalf("invalid proxy error = %v, want configuration error", err)
	}
}

func TestThemeImportWindowCloseCancelsRequest(t *testing.T) {
	for _, key := range []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY", "no_proxy", "NO_PROXY"} {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	started := make(chan context.Context, 1)
	service, err := netproxy.New(netproxy.Options{
		Path: SettingsPath(dir),
		SystemProxy: func(r *http.Request) (*url.URL, error) {
			ctx := r.Context()
			started <- ctx
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-t.Context().Done():
				return nil, t.Context().Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	w, updates := themeImportTestWindow(t, dir, service)
	const source = "https://theme.invalid/window.json"
	w.importThemeFromURL(source)
	var requestCtx context.Context
	select {
	case requestCtx = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("theme request did not reach its proxy resolver")
	}
	w.shutdown()
	select {
	case <-requestCtx.Done():
		if !errors.Is(requestCtx.Err(), context.Canceled) {
			t.Fatalf("request error = %v, want window cancellation", requestCtx.Err())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the theme request outlived its window")
	}
	waitThemeUpdate(t, updates)
	if w.themes.importErr != "" || w.activeThemeID() != colortheme.DefaultID {
		t.Fatalf("closed window received theme import result, error %q", w.themes.importErr)
	}
	if _, err := os.Stat(filepath.Join(dir, "themes")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("theme import wrote data after window close: %v", err)
	}
}

func TestThemeImportLocalizedDownloadErrors(t *testing.T) {
	err := errors.Join(fmt.Errorf("OpenVSX: %w", colortheme.ErrRemoteTransfer), fmt.Errorf("Marketplace: HTTP 502"))
	if got := remoteThemeImportError(err); got != "OpenVSX: "+locales.ThemeImportDownloadFailed()+"\nMarketplace: HTTP 502" {
		t.Fatalf("registry error did not retain both sources: %q", got)
	}
	if got := remoteThemeImportError(context.DeadlineExceeded); got != locales.ThemeImportDownloadTimeout() {
		t.Fatalf("timeout was not localized: %q", got)
	}
}

func themeImportTestProxy(t *testing.T, name, color string, onStart func(context.Context)) *url.URL {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "0.0.0.0:1" || r.Method != http.MethodGet {
			t.Errorf("unexpected proxy request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/start.json":
			if onStart != nil {
				onStart(r.Context())
			}
			http.Redirect(w, r, "/"+name+"/theme.json", http.StatusFound)
		case "/" + name + "/theme.json":
			_, _ = fmt.Fprintf(w, `{"name":%q,"type":"dark","include":"base.json"}`, name)
		case "/" + name + "/base.json":
			_, _ = fmt.Fprintf(w, `{"colors":{"editor.background":%q}}`, color)
		default:
			t.Errorf("unexpected request on proxy %s: %s", name, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	proxy, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return proxy
}

func themeImportTestWindow(t *testing.T, dir string, proxy *netproxy.Service) (*Workbench, <-chan func()) {
	t.Helper()
	w := New(Options{UserData: dir, Proxy: proxy})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 4)
	w.updateFn = func(fn func()) { updates <- fn }
	return w, updates
}

func checkThemeImport(t *testing.T, w *Workbench, updates <-chan func(), name, color string) {
	t.Helper()
	waitThemeUpdate(t, updates)
	if w.themes.importing || w.themes.importErr != "" {
		t.Fatalf("import failed: importing=%v error=%q", w.themes.importing, w.themes.importErr)
	}
	got, ok := w.themeRegistry().Lookup(w.activeThemeID())
	if !ok || got.Name != name || got.Dark == nil || got.Dark.Base.Hex() != color {
		t.Fatalf("active theme = %+v, want %q with background %s", got, name, color)
	}
	waitThemeUpdate(t, updates) // Finish persisting the active theme before cleanup.
}

func TestThemeCreateCustomAutoDefaultName(t *testing.T) {
	dir := t.TempDir()
	w := New(Options{UserData: dir})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 4)
	w.themes.updateFn = func(fn func()) { updates <- fn }

	// Calling createCustomTheme with empty customName must auto-pick a unique
	// non-empty default name and never fail with "theme name is empty".
	w.themes.importErr = "theme name is empty"
	w.themes.customName = ""
	w.createCustomTheme()
	waitThemeUpdate(t, updates)

	if w.themes.importErr != "" {
		t.Fatalf("first createCustomTheme set importErr = %q; want empty", w.themes.importErr)
	}
	firstID := w.activeThemeID()
	first, ok := w.themeRegistry().Lookup(firstID)
	if !ok {
		t.Fatalf("first created theme %q missing from registry", firstID)
	}
	if first.Name != "Huncrow Custom" {
		t.Fatalf("first created theme name = %q; want %q", first.Name, "Huncrow Custom")
	}
	if _, err := os.Stat(first.FilePath); err != nil {
		t.Fatalf("first theme file %q not written: %v", first.FilePath, err)
	}

	// Calling createCustomTheme a second time with empty customName creates a
	// second distinct theme without colliding or duplicating "Custom".
	w.themes.customName = "   "
	w.createCustomTheme()
	waitThemeUpdate(t, updates)

	if w.themes.importErr != "" {
		t.Fatalf("second createCustomTheme set importErr = %q; want empty", w.themes.importErr)
	}
	secondID := w.activeThemeID()
	if secondID == firstID {
		t.Fatalf("second createCustomTheme reused active ID %q", secondID)
	}
	second, ok := w.themeRegistry().Lookup(secondID)
	if !ok {
		t.Fatalf("second created theme %q missing from registry", secondID)
	}
	if second.Name != "Huncrow Custom 2" {
		t.Fatalf("second created theme name = %q; want %q", second.Name, "Huncrow Custom 2")
	}
	if second.FilePath == first.FilePath {
		t.Fatalf("second created theme overwrote first file %q", first.FilePath)
	}
	if _, err := os.Stat(second.FilePath); err != nil {
		t.Fatalf("second theme file %q not written: %v", second.FilePath, err)
	}

	// Switching base theme to Dracula suggests "Dracula Custom".
	w.setColorTheme("dracula")
	if got := w.suggestCustomThemeName(); got != "Dracula Custom" {
		t.Fatalf("suggestCustomThemeName(dracula) = %q; want %q", got, "Dracula Custom")
	}
	waitSettingsFile(t, filepath.Join(dir, "settings.json"), "workbench.colorTheme")
}

func TestThemeCreateCustomInlineFlow(t *testing.T) {
	dir := t.TempDir()
	w := New(Options{UserData: dir})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 4)
	w.themes.updateFn = func(fn func()) { updates <- fn }
	w.themes.importErr = "stale error"

	tt := ui.NewTester(func(c *ui.Context) {
		p := w.applyTheme(c)
		w.themeImportCard(c.Key("theme-import-card"), p)
	}, 900, 480)
	tt.Frame()

	if tt.HasText(themeStrCreateConfirmButton()) {
		t.Fatalf("inline creation bar should be hidden initially")
	}
	if !tt.HasText("stale error") {
		t.Fatalf("expected stale import error before opening creator")
	}

	// Clicking "New Custom Theme" opens the inline bar, clears stale importErr,
	// and pre-fills the focused input with a unique suggested default name.
	if err := tt.Click(themeStrCreateCustomButton()); err != nil {
		t.Fatalf("Click(%q): %v", themeStrCreateCustomButton(), err)
	}
	if !w.themes.customOpen {
		t.Fatalf("customOpen = false after clicking New Custom Theme")
	}
	if w.themes.importErr != "" {
		t.Fatalf("importErr = %q after opening creator; want empty", w.themes.importErr)
	}
	if w.themes.customName != "Huncrow Custom" {
		t.Fatalf("prefilled customName = %q; want %q", w.themes.customName, "Huncrow Custom")
	}
	if !tt.HasText(themeStrCreateConfirmButton()) || !tt.HasText(locales.ActionCancel()) {
		t.Fatalf("inline creation controls missing after opening: texts=%q", tt.Texts())
	}

	// Escape dismisses the inline creation bar cleanly.
	tt.Key(0, ui.KeyEscape)
	if w.themes.customOpen {
		t.Fatalf("customOpen = true after Escape; want false")
	}

	// Reopen, replace the selected default text by typing a custom name, and
	// press Enter to create, activate, and open the theme file.
	if err := tt.Click(themeStrCreateCustomButton()); err != nil {
		t.Fatalf("reopen Click(%q): %v", themeStrCreateCustomButton(), err)
	}
	tt.Type("Solar Amber")
	if w.themes.customName != "Solar Amber" {
		t.Fatalf("typed customName = %q; want %q", w.themes.customName, "Solar Amber")
	}
	tt.Key(0, ui.KeyEnter)
	waitThemeUpdate(t, updates)
	tt.Frame()

	if w.themes.customOpen {
		t.Fatalf("customOpen should close after creating custom theme")
	}
	if w.themes.importErr != "" {
		t.Fatalf("importErr = %q after inline creation; want empty", w.themes.importErr)
	}
	created, ok := w.themeRegistry().Lookup(w.activeThemeID())
	if !ok || created.Name != "Solar Amber" {
		t.Fatalf("active theme = (%+v, %v); want Solar Amber", created, ok)
	}
	if _, err := os.Stat(created.FilePath); err != nil {
		t.Fatalf("created theme file %q missing: %v", created.FilePath, err)
	}
	// Activating the theme saves settings.json in the background; wait for
	// it so the TempDir cleanup does not race the write (Windows refuses to
	// remove a directory a file is being renamed into).
	waitSettingsFile(t, filepath.Join(dir, "settings.json"), "workbench.colorTheme")
}

// waitSettingsFile waits until the settings file at path mentions want:
// the background save that follows a theme change has written it. Without a
// window later saves queue behind it, so the first one is all there is.
func waitSettingsFile(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("settings.json never mentioned %q: %v %q", want, err, data)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestThemeCardWholeBlockHoverAndClick(t *testing.T) {
	dir := t.TempDir()
	userFile := filepath.Join(dir, "themes", "my-custom.json")
	if err := os.MkdirAll(filepath.Dir(userFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userTheme := colortheme.Theme{
		ID:       "user:my-custom",
		Name:     "My Custom",
		Source:   "custom",
		Kind:     colortheme.KindDark,
		Dark:     colortheme.Builtin()[0].Dark,
		FilePath: userFile,
	}

	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w := New(Options{})
		w.mode = mode
		w.themes.reg = colortheme.NewRegistry([]colortheme.Theme{userTheme})
		w.set.ColorTheme = colortheme.DefaultID

		dracula, ok := w.themeRegistry().Lookup("dracula")
		if !ok {
			t.Fatal("missing built-in dracula theme")
		}

		var draculaHovered, userHovered bool
		tt := ui.NewTester(func(c *ui.Context) {
			p := w.applyTheme(c)
			ui.Row(c).Padding(theme.Space12).Gap(theme.Space12).Children(func() {
				draculaHovered = w.themeCard(c.Key("theme-"+dracula.ID), p, dracula, w.activeThemeID() == dracula.ID)
				userHovered = w.themeCard(c.Key("theme-"+userTheme.ID), p, userTheme, w.activeThemeID() == userTheme.ID)
			})
		}, 600, 240)
		tt.Frame()

		dracInfo, ok := tt.AccessByRole(ui.RoleButton, dracula.Name)
		if !ok {
			t.Fatalf("mode %v: Dracula theme card button not found", mode)
		}
		userInfo, ok := tt.AccessByRole(ui.RoleGroup, userTheme.Name)
		if !ok {
			t.Fatalf("mode %v: user theme card group not found", mode)
		}
		editInfo, ok := tt.AccessByRole(ui.RoleButton, themeStrEditTheme(userTheme.Name))
		if !ok {
			t.Fatalf("mode %v: edit icon button not found", mode)
		}
		delInfo, ok := tt.AccessByRole(ui.RoleButton, themeStrDeleteTheme(userTheme.Name))
		if !ok {
			t.Fatalf("mode %v: delete icon button not found", mode)
		}

		dracRect := dracInfo.Bounds
		// Idle pointer outside both cards.
		tt.Move(2, 2)
		if draculaHovered || userHovered {
			t.Fatalf("mode %v: idle hover dracula=%v user=%v; want both false", mode, draculaHovered, userHovered)
		}

		// Hovering over the TOP preview activates whole-card hover.
		topX := dracRect.X + dracRect.W/2
		topY := dracRect.Y + theme.ThemePreviewHeight/2
		tt.Move(topX, topY)
		if !draculaHovered {
			t.Fatalf("mode %v: hovering top preview did not hover whole card", mode)
		}

		// Hovering over the BOTTOM footer also keeps whole-card hover active.
		botX := dracRect.X + dracRect.W/2
		botY := dracRect.Y + dracRect.H - theme.Space10
		tt.Move(botX, botY)
		if !draculaHovered {
			t.Fatalf("mode %v: hovering bottom footer did not hover whole card", mode)
		}

		// Clicking top preview selects Dracula.
		tt.ClickAt(topX, topY)
		if w.activeThemeID() != dracula.ID {
			t.Fatalf("mode %v: clicking top preview set active=%q; want %q", mode, w.activeThemeID(), dracula.ID)
		}

		// Hovering user card's Edit or Delete IconButtons does NOT highlight the card body.
		tt.Move(editInfo.Bounds.X+editInfo.Bounds.W/2, editInfo.Bounds.Y+editInfo.Bounds.H/2)
		if userHovered {
			t.Fatalf("mode %v: hovering Edit action should not highlight outer card body", mode)
		}
		tt.Move(delInfo.Bounds.X+delInfo.Bounds.W/2, delInfo.Bounds.Y+delInfo.Bounds.H/2)
		if userHovered {
			t.Fatalf("mode %v: hovering Delete action should not highlight outer card body", mode)
		}

		// Clicking Delete action opens confirm dialog without switching active theme.
		tt.ClickAt(delInfo.Bounds.X+delInfo.Bounds.W/2, delInfo.Bounds.Y+delInfo.Bounds.H/2)
		if w.activeThemeID() != dracula.ID {
			t.Fatalf("mode %v: clicking Delete switched active theme to %q", mode, w.activeThemeID())
		}
		if w.ask == nil || !w.ask.open {
			t.Fatalf("mode %v: clicking Delete did not open delete confirmation", mode)
		}
		w.ask = nil

		// Clicking bottom footer of user theme card activates it.
		uRect := userInfo.Bounds
		tt.ClickAt(uRect.X+theme.Space20, uRect.Y+uRect.H-theme.Space10)
		if w.activeThemeID() != userTheme.ID {
			t.Fatalf("mode %v: clicking bottom footer set active=%q; want %q", mode, w.activeThemeID(), userTheme.ID)
		}
	}
}
