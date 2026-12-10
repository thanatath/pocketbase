package apis

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/forms"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
)

// The tools for all default routes except the logs and SQL ones (see mcp_logs.go and mcp_sql.go).

var (
	mcpPageParams = []MCPParam{
		{Name: "page", Type: "integer", Query: true},
		{Name: "perPage", Type: "integer", Query: true, Description: "Default to 30, max 1000."},
		{Name: "sort", Query: true, Description: `E.g. "-created,id".`},
		{Name: "filter", Query: true, Description: `PocketBase filter, e.g. status = "paid" && created > "2026-12-01 00:00:00". Use ~ for "contains".`},
		{Name: "fields", Query: true, Description: "Comma separated fields to return."},
	}

	mcpExpandParam     = MCPParam{Name: "expand", Query: true, Description: "Comma separated relations to expand."}
	mcpCollectionParam = MCPParam{Name: "collection", Required: true, Description: "Collection name or id."}
	mcpFilesParam      = MCPParam{Name: "files", Type: "array", Description: "Files to upload: [{field, name, base64}]."}
)

func init() {
	SkipMCPRoutes(map[string]string{
		"POST /api/mcp":               "the MCP server itself",
		"GET /api/mcp":                "the MCP server itself",
		"DELETE /api/mcp":             "the MCP server itself",
		"GET /api/mcp/settings":       "a MCP client must not be able to change its own access",
		"PATCH /api/mcp/settings":     "a MCP client must not be able to change its own access",
		"POST /api/mcp/tokens":        "a MCP client must not be able to change its own access",
		"DELETE /api/mcp/tokens/{id}": "a MCP client must not be able to change its own access",

		"GET /api/realtime":  "long-lived connection",
		"POST /api/realtime": "long-lived connection",

		"POST /api/files/token":     "used internally by file_get",
		"GET /api/backups/{key}":    "large binary file, download it from the UI",
		"POST /api/backups/upload":  "large binary file, upload it from the UI",
		"GET /api/oauth2-redirect":  "browser redirect",
		"POST /api/oauth2-redirect": "browser redirect",

		"POST /api/oauth2-redirect/confirm":                         "browser redirect",
		"POST /api/collections/{collection}/auth-refresh":           "end-user login flow",
		"POST /api/collections/{collection}/auth-with-password":     "end-user login flow",
		"POST /api/collections/{collection}/auth-with-oauth2":       "end-user login flow",
		"POST /api/collections/{collection}/auth-with-otp":          "end-user login flow",
		"POST /api/collections/{collection}/confirm-password-reset": "end-user email flow, superusers can use record_update",
		"POST /api/collections/{collection}/confirm-verification":   "end-user email flow, superusers can use record_update",
		"POST /api/collections/{collection}/request-email-change":   "end-user email flow, superusers can use record_update",
		"POST /api/collections/{collection}/confirm-email-change":   "end-user email flow, superusers can use record_update",
	})

	// server
	// ---------------------------------------------------------------
	RegisterMCPTools(
		MCPTool{
			Name:        "server_info",
			Description: "Overview of the server: token access, time, collections, logs settings and routes. Call it first.",
			ReadOnly:    true,
			Handler:     mcpServerInfo,
		},
		MCPTool{
			Name:        "health_check",
			Description: "Check the server health and whether a backup is running.",
			Route:       "GET /api/health",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "api_request",
			Description: "Send a request to any route that doesn't have its own tool, such as the custom ones from pb_hooks (see the routes in server_info).",
			Params: []MCPParam{
				{Name: "method", Required: true, Enum: []string{"GET", "POST", "PUT", "PATCH", "DELETE"}},
				{Name: "path", Required: true, Description: `E.g. "/api/custom?a=1".`},
				{Name: "body", Type: "object"},
			},
			Handler: mcpAPIRequest,
		},
		MCPTool{
			Name:        "settings_get",
			Description: "Get the app settings (secrets are hidden).",
			Route:       "GET /api/settings",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "settings_update",
			Description: "Change app settings. Send only what has to change, in the same structure as settings_get.",
			Route:       "PATCH /api/settings",
			Params: []MCPParam{
				{Name: "changes", Type: "object", Required: true},
				{Name: "confirm", Description: `Required only for logs.maxDays and logs.minLevel because they delete logs. Must be "logs".`},
			},
			Handler: func(c *MCPCall) (any, error) {
				changes, _ := c.Args["changes"].(map[string]any)
				if logs, ok := changes["logs"].(map[string]any); ok && (logs["maxDays"] != nil || logs["minLevel"] != nil) {
					if err := mcpConfirm(c.Args, "logs"); err != nil {
						return nil, err
					}
				}
				return c.Do(http.MethodPatch, "/api/settings", nil, changes)
			},
		},
		MCPTool{
			Name:        "settings_test_s3",
			Description: "Test the S3 connection.",
			Route:       "POST /api/settings/test/s3",
			Body:        forms.TestS3Filesystem{},
			Params:      []MCPParam{{Name: "filesystem", Required: true, Enum: []string{"storage", "backups"}}},
		},
		MCPTool{
			Name:        "settings_test_email",
			Description: "Send a test email.",
			Route:       "POST /api/settings/test/email",
			Body:        forms.TestEmailSend{},
			Params:      []MCPParam{{Name: "template", Required: true, Description: "E.g. verification, password-reset, email-change, otp."}},
		},
		MCPTool{
			Name:        "settings_apple_client_secret",
			Description: "Generate an Apple OAuth2 client secret.",
			Route:       "POST /api/settings/apple/generate-client-secret",
			Body:        forms.AppleClientSecretCreate{},
		},
		MCPTool{
			Name:        "crons_list",
			Description: "List all registered cron jobs.",
			Route:       "GET /api/crons",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "cron_run",
			Description: "Run a cron job now.",
			Route:       "POST /api/crons/{id}",
		},
		MCPTool{
			Name:        "backups_list",
			Description: "List the backups.",
			Route:       "GET /api/backups",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "backup_create",
			Description: "Create a backup. It may be slow for large databases.",
			Route:       "POST /api/backups",
			Body:        backupCreateForm{},
			Params:      []MCPParam{{Name: "name", Description: "Must match [a-z0-9_-].zip. Leave empty to autogenerate."}},
		},
		MCPTool{
			Name:        "backup_delete",
			Description: "Delete a backup.",
			Route:       "DELETE /api/backups/{key}",
			Confirm:     "key",
		},
		MCPTool{
			Name:        "backup_restore",
			Description: "Replace ALL current data with a backup and restart the server. Not supported on Windows. The result is available only in the logs.",
			Route:       "POST /api/backups/{key}/restore",
			Confirm:     "key",
		},
	)

	// collections
	// ---------------------------------------------------------------
	RegisterMCPTools(
		MCPTool{
			Name:        "collections_list",
			Description: "List the collections and their schema. Use fields=name,type for a short list.",
			Route:       "GET /api/collections",
			Params:      mcpPageParams,
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "collection_get",
			Description: "Get a collection schema (fields, indexes, API rules, options).",
			Route:       "GET /api/collections/{collection}",
			Params:      []MCPParam{mcpCollectionParam},
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "collection_scaffolds",
			Description: "Get the default values of each collection type.",
			Route:       "GET /api/collections/meta/scaffolds",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "collection_oauth2_providers",
			Description: "List the supported OAuth2 providers.",
			Route:       "GET /api/collections/meta/oauth2-providers",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "collection_create",
			Description: "Create a collection. Use collection_get on an existing one as example of the structure.",
			Route:       "POST /api/collections",
			RawBody:     "collection",
		},
		MCPTool{
			Name:        "collection_update",
			Description: "Change the name, API rules, indexes or options of a collection. Arrays are replaced entirely. To change fields use collection_fields.",
			Route:       "PATCH /api/collections/{collection}",
			Params: []MCPParam{
				mcpCollectionParam,
				{Name: "changes", Type: "object", Required: true, Description: "Only what has to change."},
			},
			Handler: func(c *MCPCall) (any, error) {
				changes, _ := c.Args["changes"].(map[string]any)
				if _, ok := changes["fields"]; ok {
					return nil, errors.New("use the collection_fields tool to change fields, otherwise the ones missing from the list will be deleted together with their data")
				}
				return c.Do(http.MethodPatch, "/api/collections/"+url.PathEscape(c.String("collection")), nil, changes)
			},
		},
		MCPTool{
			Name:        "collection_fields",
			Description: "Add, change or remove fields of a collection. The other fields are not touched. Use dryRun first to see the changes.",
			Route:       "PATCH /api/collections/{collection}",
			Params: []MCPParam{
				mcpCollectionParam,
				{Name: "add", Type: "array", Description: "New fields, e.g. [{name, type, required}]."},
				{Name: "update", Type: "array", Description: "Changed fields by their current name, e.g. [{name, changes: {required: true}}]. To rename set changes.name."},
				{Name: "remove", Type: "array", Description: "Names of the fields to delete together with ALL their data."},
				{Name: "dryRun", Type: "boolean"},
				{Name: "confirm", Description: "Required only with remove. Must be the same as \"collection\"."},
			},
			Handler: mcpCollectionFields,
		},
		MCPTool{
			Name:        "collection_delete",
			Description: "Delete a collection with ALL its records.",
			Route:       "DELETE /api/collections/{collection}",
			Params:      []MCPParam{mcpCollectionParam},
			Confirm:     "collection",
		},
		MCPTool{
			Name:        "collection_truncate",
			Description: "Delete ALL records of a collection.",
			Route:       "DELETE /api/collections/{collection}/truncate",
			Params:      []MCPParam{mcpCollectionParam},
			Confirm:     "collection",
		},
		MCPTool{
			Name:        "collections_import",
			Description: "Import collections. With deleteMissing the collections and fields that are not in the list are deleted with ALL their data.",
			Route:       "PUT /api/collections/import",
			Body:        collectionsImportForm{},
			Params:      []MCPParam{{Name: "collections", Required: true}},
			Confirm:     "=IMPORT",
		},
		MCPTool{
			Name:        "collection_dry_run_view",
			Description: "Test the query of a view collection without saving it.",
			Route:       "POST /api/collections/meta/dry-run-view",
			Body:        dryRunViewForm{},
		},
	)

	// records and users
	// ---------------------------------------------------------------
	RegisterMCPTools(
		MCPTool{
			Name:        "records_list",
			Description: "Search the records of a collection. Users and superusers (_superusers) are also records.",
			Route:       "GET /api/collections/{collection}/records",
			Params: append([]MCPParam{
				mcpCollectionParam,
				mcpExpandParam,
				{Name: "skipTotal", Type: "boolean", Query: true, Description: "Faster for large collections."},
			}, mcpPageParams...),
			ReadOnly: true,
		},
		MCPTool{
			Name:        "record_get",
			Description: "Get a single record.",
			Route:       "GET /api/collections/{collection}/records/{id}",
			Params:      []MCPParam{mcpCollectionParam, mcpExpandParam, {Name: "fields", Query: true}},
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "record_create",
			Description: "Create a record. New users also need password and passwordConfirm.",
			Route:       "POST /api/collections/{collection}/records",
			Params:      []MCPParam{mcpCollectionParam, {Name: "data", Type: "object", Required: true}, mcpFilesParam},
			Handler:     mcpRecordSave,
		},
		MCPTool{
			Name:        "record_update",
			Description: `Update a record. Send only what has to change. Use "field+" or "field-" to add/remove values. To change an user password set password and passwordConfirm.`,
			Route:       "PATCH /api/collections/{collection}/records/{id}",
			Params: []MCPParam{
				mcpCollectionParam,
				{Name: "id", Required: true},
				{Name: "data", Type: "object", Required: true},
				mcpFilesParam,
			},
			Handler: mcpRecordSave,
		},
		MCPTool{
			Name:        "record_delete",
			Description: "Delete a record and the ones that cascade delete with it.",
			Route:       "DELETE /api/collections/{collection}/records/{id}",
			Params:      []MCPParam{mcpCollectionParam},
		},
		MCPTool{
			Name:        "records_batch",
			Description: "Create, update or delete many records in a single transaction. Batch must be enabled in the settings.",
			Route:       "POST /api/batch",
			Body:        batchRequestsForm{},
			Params: []MCPParam{{
				Name:        "requests",
				Required:    true,
				Description: `E.g. [{"method": "POST", "url": "/api/collections/example/records", "body": {}}].`,
			}},
		},
		MCPTool{
			Name:        "file_get",
			Description: "Get an uploaded record file (image or text).",
			Route:       "GET /api/files/{collection}/{recordId}/{filename}",
			Params: []MCPParam{
				mcpCollectionParam,
				{Name: "recordId", Required: true},
				{Name: "filename", Required: true},
				{Name: "thumb", Description: `Image size, e.g. "300x300".`},
			},
			ReadOnly: true,
			Handler:  mcpFileGet,
		},
		MCPTool{
			Name:        "auth_methods",
			Description: "List the login methods of an users collection.",
			Route:       "GET /api/collections/{collection}/auth-methods",
			Params:      []MCPParam{mcpCollectionParam},
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "user_impersonate",
			Description: "Generate a login token for an user. The token is secret, don't share it.",
			Route:       "POST /api/collections/{collection}/impersonate/{id}",
			Body:        impersonateForm{},
			Params:      []MCPParam{mcpCollectionParam, {Name: "duration", Description: "In seconds."}},
		},
		MCPTool{
			Name:        "user_send_password_reset",
			Description: "Send a password reset email to an user.",
			Route:       "POST /api/collections/{collection}/request-password-reset",
			Body:        recordRequestPasswordResetForm{},
			Params:      []MCPParam{mcpCollectionParam, {Name: "email", Required: true}},
		},
		MCPTool{
			Name:        "user_send_verification",
			Description: "Send a verification email to an user.",
			Route:       "POST /api/collections/{collection}/request-verification",
			Body:        recordRequestVerificationForm{},
			Params:      []MCPParam{mcpCollectionParam, {Name: "email", Required: true}},
		},
		MCPTool{
			Name:        "user_send_otp",
			Description: "Send a one-time password email to an user.",
			Route:       "POST /api/collections/{collection}/request-otp",
			Body:        createOTPForm{},
			Params:      []MCPParam{mcpCollectionParam, {Name: "email", Required: true}},
		},
	)
}

// -------------------------------------------------------------------

func mcpServerInfo(c *MCPCall) (any, error) {
	s := c.session.server
	settings := c.App.Settings()

	collections, err := c.App.FindAllCollections()
	if err != nil {
		return nil, err
	}
	names := make([]string, len(collections))
	for i, collection := range collections {
		names[i] = collection.Name + " (" + collection.Type + ")"
	}

	access := "full"
	if c.session.token.ReadOnly {
		access = "read-only"
	}

	return map[string]any{
		"app":         settings.Meta.AppName,
		"url":         settings.Meta.AppURL,
		"access":      access,
		"timeThai":    time.Now().In(mcpThaiTime).Format(mcpTimeLayout),
		"collections": names,
		"logs": map[string]any{
			"keptDays":  settings.Logs.MaxDays,
			"minLevel":  settings.Logs.MinLevel,
			"hasUserIP": settings.Logs.LogIP,
			"hasUserId": settings.Logs.LogAuthId,
		},
		"batchEnabled":       settings.Batch.Enabled,
		"routesWithoutTools": MCPMissingRoutes(s.router.Routes()),
	}, nil
}

func mcpAPIRequest(c *MCPCall) (any, error) {
	method := c.String("method")

	u, err := url.Parse(c.String("path"))
	if err != nil || u.Host != "" || !strings.HasPrefix(u.Path, "/") {
		return nil, errors.New(`the path must start with "/"`)
	}

	mux, err := c.session.server.getMux()
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(method, u.RequestURI(), nil)
	if err != nil {
		return nil, err
	}

	// don't allow bypassing the safety checks of the dedicated tools
	_, pattern := mux.Handler(req)
	if strings.Contains(pattern, " /api/mcp") {
		return nil, errors.New("the MCP settings can be changed only from the UI")
	}
	for _, t := range c.session.server.availableTools(false) {
		if t.Route == pattern {
			return nil, fmt.Errorf("use the %s tool instead", t.Name)
		}
	}

	var body any
	if v := c.Args["body"]; v != nil {
		body = v
	}

	return c.Do(method, u.EscapedPath(), u.Query(), body)
}

func mcpCollectionFields(c *MCPCall) (any, error) {
	path := "/api/collections/" + url.PathEscape(c.String("collection"))

	res, err := c.Do(http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}

	collection, _ := res.(map[string]any)
	fields, _ := collection["fields"].([]any)

	find := func(name string) (int, error) {
		i := slices.IndexFunc(fields, func(f any) bool {
			m, _ := f.(map[string]any)
			return m["name"] == name
		})
		if name == "" || i < 0 {
			return -1, fmt.Errorf("there is no field %q", name)
		}
		return i, nil
	}

	list := func(name string) []any {
		v, _ := c.Args[name].([]any)
		return v
	}

	if len(list("add"))+len(list("update"))+len(list("remove")) == 0 {
		return nil, errors.New("nothing to change")
	}

	changes := []string{}

	for _, item := range list("update") {
		m, _ := item.(map[string]any)
		i, err := find(mcpString(m["name"]))
		if err != nil {
			return nil, err
		}
		old := fields[i].(map[string]any)
		updates, _ := m["changes"].(map[string]any)
		if len(updates) == 0 {
			return nil, fmt.Errorf("missing changes for field %q", mcpString(m["name"]))
		}
		for k, v := range updates {
			if k == "id" || k == "type" {
				return nil, fmt.Errorf("the field %s cannot be changed", k)
			}
			changes = append(changes, fmt.Sprintf("CHANGE %s.%s: %v -> %v", mcpString(m["name"]), k, old[k], v))
			old[k] = v
		}
	}

	removed := list("remove")
	for _, item := range removed {
		i, err := find(mcpString(item))
		if err != nil {
			return nil, err
		}
		fields = slices.Delete(fields, i, i+1)
		changes = append(changes, "DELETE "+mcpString(item)+" with all its data")
	}

	for _, item := range list("add") {
		m, ok := item.(map[string]any)
		if !ok || mcpString(m["name"]) == "" || mcpString(m["type"]) == "" {
			return nil, errors.New("each new field must have name and type")
		}
		// an id of existing field will replace it
		delete(m, "id")
		if _, err := find(mcpString(m["name"])); err == nil {
			return nil, fmt.Errorf("field %q already exists", m["name"])
		}
		fields = append(fields, m)
		changes = append(changes, fmt.Sprintf("ADD %v (%v)", m["name"], m["type"]))
	}

	slices.Sort(changes)

	if dryRun, _ := c.Args["dryRun"].(bool); dryRun {
		return map[string]any{"dryRun": true, "changes": changes}, nil
	}

	if len(removed) > 0 {
		if err := mcpConfirm(c.Args, c.String("collection")); err != nil {
			return nil, err
		}
	}

	if _, err := c.Do(http.MethodPatch, path, nil, map[string]any{"fields": fields}); err != nil {
		return nil, err
	}

	return map[string]any{"changes": changes}, nil
}

func mcpRecordSave(c *MCPCall) (any, error) {
	method := http.MethodPost
	path := "/api/collections/" + url.PathEscape(c.String("collection")) + "/records"
	if id := c.String("id"); id != "" {
		method = http.MethodPatch
		path += "/" + url.PathEscape(id)
	}

	files, _ := c.Args["files"].([]any)
	if len(files) == 0 {
		return c.Do(method, path, nil, c.Args["data"])
	}

	data, err := json.Marshal(c.Args["data"])
	if err != nil {
		return nil, err
	}

	var body bytes.Buffer
	mp := multipart.NewWriter(&body)
	if err := mp.WriteField(router.JSONPayloadKey, string(data)); err != nil {
		return nil, err
	}
	for _, item := range files {
		f, _ := item.(map[string]any)
		field, name := mcpString(f["field"]), filepath.Base(mcpString(f["name"]))
		content, err := base64.StdEncoding.DecodeString(mcpString(f["base64"]))
		if err != nil || len(content) == 0 || field == "" || f["name"] == nil {
			return nil, errors.New("each file must have field, name and valid base64 content")
		}
		w, err := mp.CreateFormFile(field, name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(content); err != nil {
			return nil, err
		}
	}
	if err := mp.Close(); err != nil {
		return nil, err
	}

	res, err := c.send(method, path, nil, mp.FormDataContentType(), body.Bytes())
	if err != nil {
		return nil, err
	}

	var result any
	err = json.Unmarshal(res.body.Bytes(), &result)

	return result, err
}

func mcpFileGet(c *MCPCall) (any, error) {
	// required for the protected files
	token, err := c.session.superuser.NewFileToken()
	if err != nil {
		return nil, err
	}

	query := url.Values{"token": {token}}
	if thumb := c.String("thumb"); thumb != "" {
		query.Set("thumb", thumb)
	}

	path := "/api/files/" + url.PathEscape(c.String("collection")) +
		"/" + url.PathEscape(c.String("recordId")) +
		"/" + url.PathEscape(c.String("filename"))

	res, err := c.send(http.MethodGet, path, query, "", nil)
	if err != nil {
		// don't leak the token from the url
		return nil, errors.New(strings.ReplaceAll(err.Error(), token, "***"))
	}

	data := res.body.Bytes()
	mimeType, _, _ := strings.Cut(res.header.Get("Content-Type"), ";")

	switch {
	case slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, mimeType):
		if len(data) > 3<<20 {
			return nil, errors.New("the image is too large, use thumb")
		}
		return mcpImage{mimeType: mimeType, data: data}, nil
	case utf8.Valid(data):
		return string(data), nil
	default:
		return nil, fmt.Errorf("cannot show files of type %s (%d bytes)", mimeType, len(data))
	}
}
