package jsvm

import "ganigeorgiev.com/pocketbase/pocketbase/apis"

func init() {
	params := []apis.MCPParam{
		{Name: "expression", Required: true, Description: "Cron expression in UTC (Thai time minus 7 hours)."},
		{Name: "script", Required: true, Description: "JavaScript code to run, without cronAdd(). $app is available, $os is not. Write in the logs with $app.logger().info(...)."},
		{Name: "enabled", Type: "boolean", Required: true},
	}

	apis.RegisterMCPTools(
		apis.MCPTool{
			Name:        "cron_scripts_list",
			Description: "List the cron scripts with their code, last run and last error.",
			Route:       "GET /api/cron-scripts",
			ReadOnly:    true,
		},
		apis.MCPTool{
			Name:        "cron_script_create",
			Description: "Create a cron job. It is effective immediately.",
			Route:       "POST /api/cron-scripts",
			Params:      append([]apis.MCPParam{{Name: "id", Required: true, Description: "Unique job name."}}, params...),
		},
		apis.MCPTool{
			Name:        "cron_script_update",
			Description: "Replace a cron script.",
			Route:       "PUT /api/cron-scripts/{id}",
			Params:      params,
		},
		apis.MCPTool{
			Name:        "cron_script_delete",
			Description: "Delete a cron script.",
			Route:       "DELETE /api/cron-scripts/{id}",
			Confirm:     "id",
		},
	)
}
