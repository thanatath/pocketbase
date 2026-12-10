package jsvm

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/cron"
)

func TestCronScripts(t *testing.T) {
	t.Parallel()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	// note: no hooks dir to ensure that the cron scripts work without any pb_hooks
	serve := func() http.Handler {
		app.OnServe().UnbindAll()
		app.Cron().RemoveAll()
		app.Cron().Add("existing", "0 0 * * *", func() {})
		MustRegister(app, Config{HooksDir: t.TempDir(), MigrationsDir: t.TempDir(), TypesDir: t.TempDir()})

		r, err := apis.NewRouter(app)
		if err != nil {
			t.Fatal(err)
		}
		var mux http.Handler
		err = app.OnServe().Trigger(&core.ServeEvent{App: app, Router: r}, func(e *core.ServeEvent) error {
			mux, err = e.Router.BuildMux()
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return mux
	}
	mux := serve()

	superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	superToken, _ := superuser.NewAuthToken()
	userToken, _ := user.NewAuthToken()

	call := func(token, method, path, body string, status int, contains string) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/cron-scripts"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
			t.Fatalf("%s %s %s: expected %d %q, got %d %s", method, path, body, status, contains, rec.Code, rec.Body.String())
		}
	}
	job := func(id string) *cron.Job {
		for _, j := range app.Cron().Jobs() {
			if j.Id() == id {
				return j
			}
		}
		return nil
	}

	// access
	for token, status := range map[string]int{"": 401, userToken: 403} {
		call(token, "GET", "", "", status, "")
		call(token, "POST", "", `{"id":"a","expression":"* * * * *","script":"1"}`, status, "")
		call(token, "PUT", "/a", `{"expression":"* * * * *","script":"1"}`, status, "")
		call(token, "DELETE", "/a", "", status, "")
	}

	// validation
	call(superToken, "POST", "", `{"id":"a b","expression":"* * * * *","script":"1"}`, 400, `"id":{`)
	call(superToken, "POST", "", `{"id":"__pbX","expression":"* * * * *","script":"1"}`, 400, `"id":{`)
	call(superToken, "POST", "", `{"id":"existing","expression":"* * * * *","script":"1"}`, 400, `"id":{`)
	call(superToken, "POST", "", `{"id":"a","expression":"nope","script":"1"}`, 400, `"expression":{`)
	call(superToken, "POST", "", `{"id":"a","expression":"* * * * *","script":"if ("}`, 400, `"script":{`)
	call(superToken, "POST", "", `{"id":"a","expression":"* * * * *","script":" "}`, 400, `"script":{`)
	call(superToken, "PUT", "/missing", `{"expression":"* * * * *","script":"1"}`, 404, "")
	call(superToken, "DELETE", "/existing", "", 404, "")

	// create + run
	call(superToken, "POST", "", `{"id":"a","expression":"* * * * *","enabled":true,"script":"if (typeof $os != 'undefined') throw new Error('os');\n$app.store().set('x', 1); return // c"}`, 200, `"id":"a"`)
	call(superToken, "POST", "", `{"id":"a","expression":"* * * * *","script":"1"}`, 400, `"id":{`)
	job("a").Run()
	call(superToken, "GET", "", "", 200, `"lastError":""`)
	if !app.Store().Has("x") {
		t.Fatal("expected the script to be executed")
	}

	// update + error
	call(superToken, "PUT", "/a", `{"expression":"1 * * * *","enabled":true,"script":"throw new Error('oops')"}`, 200, "oops")
	job("a").Run()
	call(superToken, "GET", "", "", 200, `"lastError":"Error: oops`)

	// persisted between restarts
	mux = serve()
	if j := job("a"); j == nil || j.Expression() != "1 * * * *" {
		t.Fatalf("expected the script to be loaded, got %v", j)
	}

	// infinite loop: no overlapping and deleting must stop it
	call(superToken, "PUT", "/a", `{"expression":"* * * * *","enabled":true,"script":"while(true){}"}`, 200, "")
	running := job("a")
	done := make(chan struct{})
	go func() { running.Run(); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/cron-scripts", nil)
		req.Header.Set("Authorization", superToken)
		mux.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), `"running":true`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected the script to be running")
		}
	}
	running.Run() // must return immediately

	// disable
	call(superToken, "PUT", "/a", `{"expression":"* * * * *","enabled":false,"script":"1"}`, 200, `"enabled":false`)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the script to be interrupted")
	}
	if job("a") != nil {
		t.Fatal("expected the disabled script to be unscheduled")
	}

	// delete
	call(superToken, "DELETE", "/a", "", 204, "")
	call(superToken, "GET", "", "", 200, "[]")
	if job("existing") == nil {
		t.Fatal("expected the existing job to be unchanged")
	}
}
