package selfupdate

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const e2ePkg = "ganigeorgiev.com/pocketbase/pocketbase"

// TestE2E updates a real server while it is receiving requests.
//
// The executables could be also prebuilt with PB_E2E_BIN=/dir go test ... (see e2eBuild).
func TestE2E(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}

	// fixed address because it is built in the executables
	l, err := net.Listen("tcp", "127.0.0.1:18998")
	if err != nil {
		t.Skip("the port for the fake GitHub is already used")
	}
	github := newFakeGitHub(t)
	proxy := &http.Server{Handler: github.Config.Handler}
	go proxy.Serve(l)
	defer proxy.Close()

	dir := t.TempDir()
	bin := filepath.Join(dir, execName())
	v1, v2, v3 := e2eBuild(t, dir, "1.0.0"), e2eBuild(t, dir, "2.0.0"), e2eBuild(t, dir, "9.9.9")
	if err := os.Rename(v1, bin); err != nil {
		t.Fatal(err)
	}
	// PocketBase runs in dev mode if it is started from the temp dir
	tmp := filepath.Join(dir, "tmp")
	_ = os.Mkdir(tmp, 0o755)
	env := append(os.Environ(), "TMP="+tmp, "TEMP="+tmp, "TMPDIR="+tmp)

	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// a slow request and a start error for v2 if fail.txt exists
	hooks := filepath.Join(dir, "pb_hooks")
	_ = os.Mkdir(hooks, 0o755)
	hook := `routerAdd("GET", "/slow", (e) => { sleep(2500); return e.string(200, "done") })
onBootstrap((e) => {
	e.next()
	if ($os.readDir(__hooks).find((f) => f.name() == "fail.txt") && toString($os.readFile($filepath.join(__hooks, "../%s.update.json"))).includes('"pending":true')) {
		throw new Error("boom")
	}

})`
	hook = fmt.Sprintf(hook, execName())
	if err := os.WriteFile(filepath.Join(hooks, "a.pb.js"), []byte(hook), 0o644); err != nil {
		t.Fatal(err)
	}

	data := filepath.Join(dir, "pb_data")
	upsert := exec.Command(bin, "superuser", "upsert", "t@example.com", "test12345678", "--dir", data)
	upsert.Env = env
	if out, err := upsert.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}

	const base = "http://127.0.0.1:18997"
	logs, _ := os.Create(filepath.Join(dir, "log.txt"))
	defer logs.Close()
	server := exec.Command(bin, "serve", "--dir", data, "--hooksDir", hooks, "--hooksWatch=false", "--http", "127.0.0.1:18997")
	server.Env = env
	server.Stdout, server.Stderr = logs, logs
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Wait() }()
	defer func() {
		if runtime.GOOS == "windows" {
			_ = exec.Command("taskkill", "/T", "/F", "/PID", fmt.Sprint(server.Process.Pid)).Run()
		} else {
			_ = server.Process.Kill()
		}
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
		}
		time.Sleep(500 * time.Millisecond)
		if t.Failed() {
			t.Log(string(read(logs.Name())))
		}
	}()

	// always with a new connection
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 30 * time.Second}
	token := ""
	send := func(method, path, body string) (int, string, error) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", token)
		res, err := client.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return res.StatusCode, string(b), err
	}
	type view struct {
		CurrentVersion string `json:"currentVersion"`
		Previous       string `json:"previous"`
		Error          string `json:"error"`
		Token          string `json:"token"`
	}
	waitVersion := func(version string) (v view) {
		t.Helper()
		for range 150 {
			if _, body, err := send("GET", "/api/update", ""); err == nil {
				if json.Unmarshal([]byte(body), &v); v.CurrentVersion == version {
					return v
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("Expected version %s, got %+v", version, v)
		return v
	}

	started := false
	for range 100 {
		if _, _, err := send("GET", "/api/health", ""); err == nil {
			started = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !started {
		t.Fatal("The server didn't start")
	}
	_, body, _ := send("POST", "/api/collections/_superusers/auth-with-password", `{"identity":"t@example.com","password":"test12345678"}`)
	var auth view
	if err := json.Unmarshal([]byte(body), &auth); err != nil || auth.Token == "" {
		t.Fatal(err, body)
	}
	token = auth.Token
	waitVersion("1.0.0")
	pid := server.Process.Pid

	// constant traffic
	var total, failed atomic.Int64
	var slowest atomic.Int64
	var firstErr atomic.Value
	stop := make(chan bool)
	for range 5 {
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				now := time.Now()
				status, body, err := send("GET", "/api/health", "")
				total.Add(1)
				if took := time.Since(now).Milliseconds(); took > slowest.Load() {
					slowest.Store(took)
				}
				if err != nil || status != 200 {
					failed.Add(1)
					firstErr.CompareAndSwap(nil, fmt.Sprint(status, body, err))
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	expectTraffic := func(step string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		t.Logf("%s: %d requests, %d failed, slowest %dms, first error: %v", step, total.Load(), failed.Load(), slowest.Load(), firstErr.Load())
		if failed.Load() > 0 && runtime.GOOS != "windows" {
			t.Errorf("%s: expected no failed requests", step)
		}
		total.Store(0)
		failed.Store(0)
		slowest.Store(0)
		firstErr = atomic.Value{}
	}
	defer close(stop)

	// a connected realtime client must not block the restart
	realtime, err := (&http.Client{}).Get(base + "/api/realtime")
	if err != nil {
		t.Fatal(err)
	}
	defer realtime.Body.Close()

	// update
	github.set("v2.0.0", makeZip(t, map[string][]byte{"LICENSE.md": nil, execName(): read(v2)}))
	time.Sleep(200 * time.Millisecond)
	if status, body, err := send("POST", "/api/update", `{"version":"2.0.0"}`); status != 204 {
		t.Fatal(status, body, err)
	}
	slow := make(chan string, 1)
	go func() {
		_, body, err := send("GET", "/slow", "")
		slow <- fmt.Sprint(body, err)
	}()
	if res := <-slow; res != "done<nil>" {
		t.Errorf("Expected the running request to finish, got %s", res)
	}
	if v := waitVersion("2.0.0"); v.Previous != "1.0.0" || v.Error != "" {
		t.Errorf("Unexpected %+v", v)
	}
	expectTraffic("update")
	if _, err := os.Stat(filepath.Join(data, ".pb_update", "data.db")); err != nil {
		t.Error("Expected database backup", err)
	}

	// rollback and then update again (also to test multiple restarts in a row)
	if status, body, err := send("POST", "/api/update/rollback", ""); status != 204 {
		t.Fatal(status, body, err)
	}
	if v := waitVersion("1.0.0"); v.Previous != "2.0.0" {
		t.Errorf("Unexpected %+v", v)
	}
	expectTraffic("rollback")

	// wrong executable version
	github.set("v3.0.0", makeZip(t, map[string][]byte{execName(): read(v3)}))
	if status, body, _ := send("POST", "/api/update", `{"version":"3.0.0"}`); status != 400 || !strings.Contains(body, "wrong version") {
		t.Fatal(status, body)
	}

	// a version that fails to start
	if err := os.WriteFile(filepath.Join(hooks, "fail.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	github.set("v2.0.0", makeZip(t, map[string][]byte{execName(): read(v2)}))
	if status, body, err := send("POST", "/api/update", `{"version":"2.0.0"}`); status != 204 {
		t.Fatal(status, body, err)
	}
	time.Sleep(1500 * time.Millisecond)
	v := waitVersion("1.0.0")
	if !strings.Contains(v.Error, "boom") {
		t.Errorf("Expected to restore the old version, got %+v", v)
	}

	if runtime.GOOS != "windows" {
		select {
		case err := <-stopped:
			t.Error("Expected the same process", pid, err)
		default:
		}
	}
}

// e2eBuild returns an executable with the specified version.
func e2eBuild(t *testing.T, dir, version string) string {
	t.Helper()

	out := filepath.Join(dir, "build_"+version+filepath.Ext(execName()))

	if prebuilt := os.Getenv("PB_E2E_BIN"); prebuilt != "" {
		b, err := os.ReadFile(filepath.Join(prebuilt, filepath.Base(out)))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, b, 0o755); err != nil {
			t.Fatal(err)
		}
		return out
	}

	cmd := exec.Command("go", "build", "-o", out, "-ldflags", fmt.Sprintf(
		"-X %s.Version=%s -X %s/plugins/selfupdate.githubURL=http://127.0.0.1:18998", e2ePkg, version, e2ePkg,
	), e2ePkg+"/examples/base")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}

	return out
}
