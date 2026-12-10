package selfupdate

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

func TestIsNewer(t *testing.T) {
	for _, s := range []struct {
		latest, current string
		expected        bool
	}{
		{"v1.0.0", "(untracked)", true}, // local build
		{"v1.0.1", "1.0.0", true},
		{"v1.10.0", "1.9.9", true},
		{"v1.0.0", "1.0.0", false},
		{"v1.0.0", "1.0.1", false},
		{"v0.43.1-next", "0.43.0", false}, // unsupported tag
		{"nightly", "(untracked)", false},
		{"", "", false},
	} {
		if v := isNewer(s.latest, s.current); v != s.expected {
			t.Errorf("%v: got %v", s, v)
		}
	}
}

func TestFindAsset(t *testing.T) {
	r := &release{Assets: []asset{{Name: "pocketbase_1.0.0_linux_arm64.zip"}, {Name: "pocketbase_1.0.0_linux_armv7.zip"}, {Name: "pocketbase_1.0.0_windows_amd64.zip"}}}
	for arch, expected := range map[string]string{"arm64": "arm64", "arm": "armv7", "amd64": ""} {
		a, err := r.findAsset("linux", arch)
		if (err != nil) != (expected == "") || (a != nil && !strings.HasSuffix(a.Name, "_linux_"+expected+".zip")) {
			t.Errorf("%s: got %v, %v", arch, a, err)
		}
	}
}

// makeZip returns a release zip with the specified files.
func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func execName() string {
	if runtime.GOOS == "windows" {
		return "pocketbase.exe"
	}
	return "pocketbase"
}

// fakeGitHub serves a single release.
type fakeGitHub struct {
	*httptest.Server
	tag    string
	zip    []byte
	digest string
	status int
	hits   int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{status: 200}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file.zip" {
			_, _ = w.Write(g.zip)
			return
		}
		g.hits++
		w.WriteHeader(g.status)
		fmt.Fprintf(w, `{"tag_name":%q,"body":"notes","html_url":"https://example.com","assets":[{"name":"pocketbase_%s_%s_%s.zip","browser_download_url":"%s/file.zip","digest":%q}]}`,
			g.tag, g.tag, runtime.GOOS, strings.Replace(runtime.GOARCH, "arm", "armv7", 1), g.URL, g.digest)
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *fakeGitHub) set(tag string, zip []byte) {
	g.tag, g.zip, g.digest = tag, zip, digest(zip)
}

func TestExtractExec(t *testing.T) {
	dir := t.TempDir()
	src, dest := filepath.Join(dir, "a.zip"), filepath.Join(dir, "out")

	write := func(files map[string][]byte) {
		if err := os.WriteFile(src, makeZip(t, files), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(map[string][]byte{"LICENSE.md": []byte("x"), "../../" + execName(): []byte("bin")})
	if err := extractExec(src, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "bin" {
		t.Fatalf("Got %q", b)
	}

	write(map[string][]byte{"LICENSE.md": []byte("x")})
	if err := extractExec(src, dest); err == nil {
		t.Fatal("Expected missing executable error")
	}
}

type fixture struct {
	t        *testing.T
	app      *tests.TestApp
	plugin   *Plugin
	mux      http.Handler
	github   *fakeGitHub
	exec     string
	token    string
	restarts chan bool
}

func newFixture(t *testing.T, version string) *fixture {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	f := &fixture{t: t, app: app, github: newFakeGitHub(t), exec: filepath.Join(t.TempDir(), execName()), restarts: make(chan bool, 10)}
	if err := os.WriteFile(f.exec, []byte("current"), 0o755); err != nil {
		t.Fatal(err)
	}

	f.plugin = f.register(version)

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	err = app.OnServe().Trigger(&core.ServeEvent{App: app, Router: r}, func(e *core.ServeEvent) error {
		for _, route := range apis.MCPMissingRoutes(r.Routes()) {
			t.Errorf("%s has no MCP tool (see CLAUDE.md)", route)
		}
		for _, tool := range apis.MCPStaleRoutes(r.Routes()) {
			t.Errorf("MCP tool for a missing route: %s", tool)
		}
		f.mux, err = r.BuildMux()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	f.token, _ = superuser.NewAuthToken()

	return f
}

func (f *fixture) register(version string) *Plugin {
	p, err := Register(f.app, Config{Version: version, Repo: "a/b", apiURL: f.github.URL, exec: f.exec})
	if err != nil {
		f.t.Fatal(err)
	}
	p.restart = func() error { f.restarts <- true; return nil }
	return p
}

func (f *fixture) send(method, path, body, token string, status int, contains string) {
	f.t.Helper()
	req := httptest.NewRequest(method, "/api/update"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
		f.t.Fatalf("%s %s: expected %d %q, got %d %s", method, path, status, contains, rec.Code, rec.Body.String())
	}
}

func (f *fixture) expectExec(current, old string) {
	f.t.Helper()
	a, _ := os.ReadFile(f.exec)
	b, _ := os.ReadFile(f.plugin.oldExec())
	if string(a) != current || string(b) != old {
		f.t.Fatalf("Expected current %q and old %q, got %q and %q", current, old, a, b)
	}
	if _, err := os.Stat(f.plugin.newExec()); err == nil {
		f.t.Fatal("Expected the temp executable to be deleted")
	}
}

// (the MCP coverage is also checked here by newFixture)
func TestMCPCoverageAndApi(t *testing.T) {
	f := newFixture(t, "1.0.0")

	user, _ := f.app.FindAuthRecordByEmail("users", "test@example.com")
	userToken, _ := user.NewAuthToken()
	for _, r := range []string{"GET ", "POST ", "POST /rollback"} {
		method, path, _ := strings.Cut(r, " ")
		f.send(method, path, `{"version":"2.0.0"}`, "", 401, "")
		f.send(method, path, `{"version":"2.0.0"}`, userToken, 403, "")
	}

	// no releases
	f.github.status = 404
	f.send("GET", "", "", f.token, 200, `"hasUpdate":false`)
	f.send("POST", "", `{"version":"2.0.0"}`, f.token, 400, "not the latest")

	// GitHub error (the cached result remains)
	f.github.status = 500
	f.send("GET", "?refresh=1", "", f.token, 200, "status 500")
	f.send("GET", "", "", f.token, 200, `"checkError":""`)

	// new version and cache
	f.github.status = 200
	f.github.set("v2.0.0", makeZip(t, map[string][]byte{execName(): []byte("not an executable")}))
	f.send("GET", "?refresh=1", "", f.token, 200, `"hasUpdate":true`)
	hits := f.github.hits
	f.send("GET", "", "", f.token, 200, `"hasUpdate":true`)
	if f.github.hits != hits {
		t.Fatal("Expected to use the cache")
	}

	// nothing must change on error
	f.send("POST", "", `{"version":"1.5.0"}`, f.token, 400, "not the latest")
	f.send("POST", "", `{"version":"2.0.0"}`, f.token, 400, "doesn't work on this machine")
	f.github.digest = digest([]byte("other"))
	f.send("POST", "", `{"version":"2.0.0"}`, f.token, 400, "wrong checksum")
	f.github.digest = ""
	f.send("POST", "", `{"version":"2.0.0"}`, f.token, 400, "SHA256")
	f.github.set("v2.0.0", makeZip(t, map[string][]byte{"other": nil}))
	f.send("POST", "", `{"version":"2.0.0"}`, f.token, 400, "there is no")
	f.github.set("v1.0.0", nil)
	f.send("POST", "", `{"version":"1.0.0"}`, f.token, 400, "already installed")
	f.send("POST", "/rollback", "", f.token, 400, "no previous version")
	f.expectExec("current", "")
	if len(f.restarts) != 0 || f.plugin.getState().Pending {
		t.Fatal("Expected no restart")
	}

	// locked
	f.app.Store().Set(core.StoreKeyActiveBackup, "x")
	f.send("POST", "", `{"version":"2.0.0"}`, f.token, 400, "backup")
	f.app.Store().Remove(core.StoreKeyActiveBackup)

	// rollback
	_ = os.WriteFile(f.plugin.oldExec(), []byte("old"), 0o755)
	f.send("POST", "/rollback", "", f.token, 204, "")
	f.expectExec("old", "current")
	if <-f.restarts; f.plugin.getState().Previous != "1.0.0" {
		t.Fatalf("Unexpected state %+v", f.plugin.getState())
	}
	f.send("POST", "/rollback", "", f.token, 400, "in progress") // until restarted
}

func TestCopyDB(t *testing.T) {
	f := newFixture(t, "1.0.0")
	dir := filepath.Join(t.TempDir(), "it's a dir")
	for range 2 { // must overwrite the previous one
		if err := f.plugin.copyDB(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
	}
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer app.ClearBootstrap()
	if _, err := app.FindAuthRecordByEmail("users", "test@example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreAfterFailedStart(t *testing.T) {
	f := newFixture(t, "1.0.0")
	startErr := errors.New("test failure")

	newVersion := func() *Plugin {
		t.Helper()
		_ = os.WriteFile(f.exec, []byte("new"), 0o755)
		_ = os.WriteFile(f.plugin.oldExec(), []byte("old"), 0o755)
		if err := f.plugin.saveState(func(s *state) { *s = state{Previous: "1.0.0", Pending: true} }); err != nil {
			t.Fatal(err)
		}
		return f.register("2.0.0")
	}

	expectRestored := func(p *Plugin, restored bool) {
		t.Helper()
		if err := p.HandleStartError(startErr); !errors.Is(err, startErr) {
			t.Fatalf("Expected the original error, got %v", err)
		}
		s := p.loadState()
		if !restored {
			f.expectExec("new", "old")
			if len(f.restarts) != 0 {
				t.Fatal("Expected no restart")
			}
			return
		}
		f.expectExec("old", "new")
		if len(f.restarts) != 1 || s.Pending || !strings.Contains(s.Error, "test failure") || s.Previous != "2.0.0" {
			t.Fatalf("Expected restart and cleared state, got %d, %+v", len(f.restarts), s)
		}
		<-f.restarts
	}

	// other commands
	p := newVersion()
	p.beforeStart(false)
	expectRestored(p, false)

	// successful start
	p = newVersion()
	p.beforeStart(true)
	if err := p.HandleStartError(nil); err != nil || len(f.restarts) != 0 {
		t.Fatal("Expected no changes without an error")
	}
	p.markHealthy()
	expectRestored(p, false)

	// start error
	p = newVersion()
	p.beforeStart(true)
	expectRestored(p, true)

	// crashes
	newVersion()
	for range maxBootAttempts {
		p = f.register("2.0.0")
		p.beforeStart(true)
		if p.restoring {
			t.Fatal("Restored too early")
		}
	}
	p = f.register("2.0.0")
	p.beforeStart(true)
	if !p.restoring {
		t.Fatal("Expected to restore the old version after too many crashes")
	}
	expectRestored(p, true)
}
