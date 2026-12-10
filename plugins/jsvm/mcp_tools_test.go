package jsvm

import (
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

// see also TestMCPCoverage in the apis package
func TestMCPCoverage(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	MustRegister(app, Config{HooksDir: t.TempDir(), MigrationsDir: t.TempDir(), TypesDir: t.TempDir()})

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}

	err = app.OnServe().Trigger(&core.ServeEvent{App: app, Router: r}, func(e *core.ServeEvent) error {
		for _, route := range apis.MCPMissingRoutes(r.Routes()) {
			t.Errorf("%s has no MCP tool. Add it in plugins/jsvm/mcp_tools.go (see CLAUDE.md)", route)
		}
		for _, tool := range apis.MCPStaleRoutes(r.Routes()) {
			t.Errorf("MCP tool for a missing route: %s", tool)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
