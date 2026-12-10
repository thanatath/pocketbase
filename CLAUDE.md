# PocketBase (custom fork)

## Every new feature needs a MCP tool

The app can be managed by AI through its MCP server (Settings > MCP). It must cover everything that a superuser can do.

When adding or changing an `/api` route:

1. Add or update its tool with `RegisterMCPTools` in `apis/mcp_tools.go` (or `mcp_logs.go`, `mcp_sql.go`, `plugins/jsvm/mcp_tools.go`, `plugins/selfupdate`).
   Usually it is only a name, description and route; a custom `Handler` is needed only for extra safety checks.
   - `ReadOnly: true` only if it cannot change or leak anything (read-only tokens can use it).
   - `Confirm` if it deletes data or cannot be undone.
   - If it makes no sense for an AI, add it in `SkipMCPRoutes` with the reason.
2. Run `UPDATE_MCP_TOOLS=1 go test ./apis -run TestMCPToolsSnapshot` and review the diff of `apis/mcp_tools_snapshot.json`.
3. Run `go test ./apis ./plugins/jsvm ./plugins/selfupdate -run MCP`. It fails if there is a route without tool (or a tool without route).

The tests also run before each commit (`.githooks/pre-commit`). Enable it once per clone: `git config core.hooksPath .githooks`.

Custom routes from pb_hooks don't need anything, the `api_request` tool can call them.

## UI

After changing `ui/src` run `cd ui && npx vite build` and commit `ui/dist` too.

## Releases

Settings > Updates (`plugins/selfupdate`) installs the latest GitHub release of this repository. A release must:

- have a `vX.Y.Z` tag higher than the previous one and not be a draft or a prerelease
- have `*_{os}_{arch}.zip` files with the executable (the GoReleaser default names)
- be built with `-X ganigeorgiev.com/pocketbase/pocketbase.Version=X.Y.Z`

`go test ./plugins/selfupdate` updates a real server under load. On unix it must not have a single failed request.

To release run the Release workflow (`gh workflow run Release -f bump=minor`).
