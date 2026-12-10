package apis_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

// TestMCPCoverage fails if a route is added, changed or removed without updating the MCP tools.
func TestMCPCoverage(t *testing.T) {
	t.Parallel()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}

	for _, route := range apis.MCPMissingRoutes(r.Routes()) {
		t.Errorf("%s has no MCP tool. Add it in apis/mcp_*.go or list it in SkipMCPRoutes with a reason (see CLAUDE.md)", route)
	}
	for _, tool := range apis.MCPStaleRoutes(r.Routes()) {
		t.Errorf("MCP tool or skip for a missing route: %s", tool)
	}

	if missing := apis.MCPMissingRoutes([]string{"GET /api/new", "GET /not-api"}); len(missing) != 1 {
		t.Errorf("Expected the new route to be reported, got %v", missing)
	}
}

type mcpTester struct {
	t   *testing.T
	mux http.Handler
}

func (m mcpTester) send(method, path, token, ip, body string, headers ...string) (int, string) {
	m.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = ip + ":1234"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	m.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// call returns the text of the tool result.
func (m mcpTester) call(token, tool, args string) string {
	m.t.Helper()
	status, body := m.send("POST", "/api/mcp", token, "192.168.1.5",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
	var res struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil || status != 200 || len(res.Result.Content) == 0 {
		return body
	}
	if res.Result.IsError {
		return "ERROR: " + res.Result.Content[0].Text
	}
	return res.Result.Content[0].Text
}

func (m mcpTester) contains(result string, parts ...string) {
	m.t.Helper()
	for _, p := range parts {
		not, unwanted := strings.CutPrefix(p, "!")
		if unwanted && strings.Contains(result, not) || !unwanted && !strings.Contains(result, p) {
			m.t.Errorf("Expected %q in\n%s", p, result[:min(len(result), 1500)])
		}
	}
}

func TestMCPServer(t *testing.T) {
	t.Parallel()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	m := mcpTester{t: t}
	err = app.OnServe().Trigger(&core.ServeEvent{App: app, Router: r}, func(e *core.ServeEvent) error {
		e.Router.GET("/api/custom", func(e *core.RequestEvent) error { return e.String(200, "custom "+e.Auth.Id) })
		m.mux, err = e.Router.BuildMux()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := superuser.NewAuthToken()
	user, _ := app.FindAuthRecordByEmail("users", "test@example.com")
	userToken, _ := user.NewAuthToken()

	const lan = "192.168.1.5"
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	expect := func(wantStatus int, want string, status int, body string) {
		t.Helper()
		if status != wantStatus || !strings.Contains(body, want) {
			t.Fatalf("Expected %d %q, got %d %s", wantStatus, want, status, body)
		}
	}
	do := func(wantStatus int, want, method, path, token, ip, body string, headers ...string) string {
		t.Helper()
		status, res := m.send(method, path, token, ip, body, headers...)
		expect(wantStatus, want, status, res)
		return res
	}
	newToken := func(body string) (id, raw string) {
		t.Helper()
		var res struct{ Id, Token string }
		if err := json.Unmarshal([]byte(do(200, "pbmcp_", "POST", "/api/mcp/tokens", admin, lan, body)), &res, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		return res.Id, res.Token
	}

	// settings access
	do(401, "", "GET", "/api/mcp/settings", "", lan, "")
	do(403, "", "GET", "/api/mcp/settings", userToken, lan, "")
	do(403, "", "POST", "/api/mcp/tokens", userToken, lan, `{"name":"x"}`)
	do(400, "allowedIPs", "PATCH", "/api/mcp/settings", admin, lan, `{"allowedIPs":["192.168.1.x"]}`)
	do(400, "allowedIPs", "PATCH", "/api/mcp/settings", admin, lan, `{"allowedIPs":[]}`)
	do(400, "name", "POST", "/api/mcp/tokens", admin, lan, `{"name":"bad\r\nname"}`)
	do(400, "days", "POST", "/api/mcp/tokens", admin, lan, `{"name":"x","days":-1}`)

	readId, read := newToken(`{"name":"reader"}`) // read-only by default
	_, full := newToken(`{"name":"writer","readOnly":false,"days":1}`)

	// connecting
	do(403, "disabled", "POST", "/api/mcp", full, lan, list)
	do(200, `"enabled":true`, "PATCH", "/api/mcp/settings", admin, lan, `{"enabled":true,"allowedIPs":["192.168.1.0/24","172.18.0.1"]}`)
	do(200, "server_info", "POST", "/api/mcp", full, lan, list)
	do(403, "10.0.0.1", "POST", "/api/mcp", full, "10.0.0.1", list)
	do(403, "8.8.8.8", "POST", "/api/mcp", full, "172.18.0.1", list, "X-Forwarded-For", "8.8.8.8, 172.18.0.1") // behind a proxy
	do(403, "8.8.8.8", "POST", "/api/mcp", full, "172.18.0.1", list, "CF-Connecting-IP", "8.8.8.8")
	do(200, "server_info", "POST", "/api/mcp", full, "172.18.0.1", list, "X-Forwarded-For", lan)
	for _, invalid := range []string{"", admin, full + "x", "pbmcp_"} {
		do(401, "", "POST", "/api/mcp", invalid, lan, list)
	}
	do(401, "", "GET", "/api/settings", full, lan, "") // the token is only for MCP

	settings := do(200, "reader", "GET", "/api/mcp/settings", admin, lan, "")
	m.contains(settings, `"lastSeen"`, `"lastBlocked"`, "!hash", "!"+full)

	// read-only
	m.contains(do(200, "", "POST", "/api/mcp", read, lan, list), "records_list", "logs_search", "sql_query", "!record_delete", "!api_request", "!settings_update")
	m.contains(m.call(read, "record_delete", `{"collection":"demo1","id":"x"}`), "unknown tool")
	m.contains(m.call(read, "server_info", `{}`), `"access":"read-only"`, "demo1")

	// all tools without arguments must not break
	var tools struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Required []string `json:"required"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(do(200, "", "POST", "/api/mcp", read, lan, list)), &tools); err != nil || len(tools.Result.Tools) < 10 {
		t.Fatal(err, len(tools.Result.Tools))
	}
	for _, tool := range tools.Result.Tools {
		res := m.call(read, tool.Name, `{}`)
		if strings.HasPrefix(res, "ERROR") != (len(tool.InputSchema.Required) > 0) {
			t.Errorf("%s: %s", tool.Name, res)
		}
	}

	// arguments
	m.contains(m.call(full, "records_list", `{"collection":"demo1","unknown":1}`), "ERROR", "unknown parameter")
	m.contains(m.call(full, "records_list", `{}`), "ERROR", `missing required parameter "collection"`)

	// records
	m.contains(m.call(full, "records_list", `{"collection":"demo2","perPage":1,"fields":"id"}`), `"perPage":1`, `"id":`, "!title")
	m.contains(m.call(full, "record_create", `{"collection":"demo2","data":{"title":"from mcp"}}`), "from mcp")
	m.contains(m.call(full, "records_list", `{"collection":"demo2","filter":"title='from mcp'"}`), `"totalItems":1`)
	m.contains(m.call(full, "record_update", `{"collection":"demo2","id":"../demo3","data":{}}`), "ERROR")
	m.contains(m.call(full, "record_create", `{"collection":"demo1","data":{"text":"with file"},"files":[{"field":"file_one","name":"a.txt","base64":"aGVsbG8="}]}`), "with file", ".txt")

	// api_request
	m.contains(m.call(full, "api_request", `{"method":"GET","path":"/api/custom"}`), "custom "+superuser.Id)
	m.contains(m.call(full, "api_request", `{"method":"DELETE","path":"/api/collections/demo2"}`), "ERROR", "collection_delete")
	m.contains(m.call(full, "api_request", `{"method":"POST","path":"/api/mcp/tokens","body":{"name":"x"}}`), "ERROR", "only from the UI")
	m.contains(m.call(full, "api_request", `{"method":"GET","path":"/api//mcp/settings"}`), "ERROR")

	// schema
	m.contains(m.call(full, "collection_update", `{"collection":"demo2","changes":{"fields":[]}}`), "ERROR", "collection_fields")
	m.contains(m.call(full, "collection_fields", `{"collection":"demo2","remove":["title"],"dryRun":true}`), "DELETE title")
	m.contains(m.call(full, "collection_fields", `{"collection":"demo2","remove":["active"]}`), "ERROR", "approval")
	m.contains(m.call(full, "collection_fields", `{"collection":"demo2","add":[{"name":"note","type":"text"}],"update":[{"name":"title","changes":{"max":500}}]}`), "ADD note")
	collection, _ := app.FindCollectionByNameOrId("demo2")
	if collection.Fields.GetByName("note") == nil || collection.Fields.GetByName("active") == nil || collection.Fields.GetByName("title") == nil {
		t.Error("Expected the other fields to remain")
	}
	m.contains(m.call(full, "collection_truncate", `{"collection":"demo2"}`), "ERROR", "approval")

	// sql
	m.contains(m.call(read, "sql_query", `{"query":"select title from demo2 where title='from mcp'"}`), `"rows":[["from mcp"]]`)
	m.contains(m.call(read, "sql_query", `{"query":"select * from users"}`), "test@example.com", "!tokenKey", "!password", "!$2a$")
	m.contains(m.call(read, "sql_query", `{"query":"select * from \"_superusers\""}`), "test@example.com", "!tokenKey", "!password")
	m.contains(m.call(read, "sql_query", `{"query":"with t as (select * from main.users) select * from t"}`), "ERROR")
	for _, q := range []string{"delete from demo2", "with x as (select 1) delete from demo2", "select 1; delete from demo2", "select * from _params", "select data from sqlite_dbpage", "select tokenKey from users"} {
		m.contains(m.call(read, "sql_query", `{"query":"`+q+`"}`), "ERROR")
	}
	m.contains(m.call(full, "sql_execute", `{"query":"update demo2 set title='x'"}`), "ERROR", "approval")
	m.contains(m.call(full, "records_list", `{"collection":"demo2","filter":"title='from mcp'"}`), `"totalItems":1`)

	// logs
	if err := tests.StubLogsData(app); err != nil {
		t.Fatal(err)
	}
	m.contains(m.call(read, "logs_search", `{"status":"error"}`), "timeThai", `"totalItems":1`)
	m.contains(m.call(read, "logs_search", `{"since":"2022-05-01 17:00","until":"2022-05-01 17:30","text":"it's"}`), `"totalItems":0`)
	m.contains(m.call(read, "logs_search", `{"since":"bad"}`), "ERROR", "invalid time")
	m.contains(m.call(read, "logs_search", `{"since":"30000d"}`), "test_message1")
	m.contains(m.call(read, "logs_summary", `{"groupBy":"status","since":"30000d"}`), `"value":"400"`, `"errors":1`)
	m.contains(m.call(read, "logs_summary", `{"groupBy":"hour"}`), "Thai")
	m.contains(m.call(read, "logs_summary", `{"groupBy":"ip); drop table _logs"}`), "ERROR", "must be one of")

	// deleted token and user
	do(204, "", "DELETE", "/api/mcp/tokens/"+readId, admin, lan, "")
	do(401, "", "POST", "/api/mcp", read, lan, list)
	if err := app.Delete(superuser); err != nil {
		t.Fatal(err)
	}
	do(401, "", "POST", "/api/mcp", full, lan, list)
}

// TestMCPToolsSnapshot fails if the tools or their parameters have changed (e.g. after changing a form struct).
//
// If the change is expected run: UPDATE_MCP_TOOLS=1 go test ./apis -run TestMCPToolsSnapshot
func TestMCPToolsSnapshot(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(apis.MCPSchemas(), json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}

	const file = "mcp_tools_snapshot.json"

	if os.Getenv("UPDATE_MCP_TOOLS") != "" {
		if err := os.WriteFile(file, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	expected, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(strings.ReplaceAll(string(expected), "\r\n", "\n")) != string(raw) {
		t.Fatal("The MCP tools have changed. Review them and run: UPDATE_MCP_TOOLS=1 go test ./apis -run TestMCPToolsSnapshot")
	}
}
