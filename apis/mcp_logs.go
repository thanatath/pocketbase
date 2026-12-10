package apis

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/tools/search"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const mcpTimeLayout = "2006-01-02 15:04:05"

var mcpThaiTime = time.FixedZone("Asia/Bangkok", 7*60*60)

var mcpLogLevels = map[string]int{"debug": -4, "info": 0, "warn": 4, "error": 8}

// the group by options of logs_summary
var mcpLogGroups = map[string]string{
	"url":       "CASE instr(json_extract([[data]], '$.url'), '?') WHEN 0 THEN json_extract([[data]], '$.url') ELSE substr(json_extract([[data]], '$.url'), 1, instr(json_extract([[data]], '$.url'), '?') - 1) END",
	"status":    "json_extract([[data]], '$.status')",
	"method":    "json_extract([[data]], '$.method')",
	"user":      "json_extract([[data]], '$.authId')",
	"auth":      "json_extract([[data]], '$.auth')",
	"ip":        "json_extract([[data]], '$.userIP')",
	"userAgent": "json_extract([[data]], '$.userAgent')",
	"error":     "json_extract([[data]], '$.error')",
	"message":   "[[message]]",
	"level":     "[[level]]",
	"hour":      "strftime('%Y-%m-%d %H:00', [[created]], '+7 hours')",
	"day":       "strftime('%Y-%m-%d', [[created]], '+7 hours')",
}

var mcpLogFilterParams = []MCPParam{
	{Name: "since", Description: `Thai time (e.g. "2026-12-10 09:00") or how long ago (e.g. "30m", "2h", "3d").`},
	{Name: "until", Description: "Same format as since."},
	{Name: "text", Description: "Text to find anywhere in the log."},
	{Name: "level", Description: "Minimum level.", Enum: []string{"debug", "info", "warn", "error"}},
	{Name: "status", Description: `HTTP status: "404", "5xx" or "error" (400 and above).`},
	{Name: "method", Description: "HTTP method."},
	{Name: "url", Description: "Text in the url."},
	{Name: "user", Description: "User id. Requires logs.logAuthId in the settings."},
	{Name: "ip"},
	{Name: "minTime", Type: "number", Description: "Minimum duration in milliseconds."},
	{Name: "filter", Description: `Additional PocketBase filter, e.g. data.auth = "users".`},
}

func init() {
	RegisterMCPTools(
		MCPTool{
			Name:        "logs_search",
			Description: "Search the logs: requests, errors, cron scripts and MCP calls. The new logs are available after a few seconds. To follow an user set user and sort=created.",
			Route:       "GET /api/logs",
			ReadOnly:    true,
			Params: append([]MCPParam{
				{Name: "page", Type: "integer"},
				{Name: "perPage", Type: "integer", Description: "Default to 50."},
				{Name: "sort", Description: `Default to "-created" (newest first). E.g. "-data.execTime" for the slowest.`},
			}, mcpLogFilterParams...),
			Handler: mcpLogsSearch,
		},
		MCPTool{
			Name:        "logs_summary",
			Description: "Count the logs by url, user, error, etc. with the total errors and durations. E.g. to find what fails the most or is the slowest.",
			ReadOnly:    true,
			Params: append([]MCPParam{
				{Name: "groupBy", Required: true, Enum: []string{"url", "status", "method", "user", "auth", "ip", "userAgent", "error", "message", "level", "hour", "day"}},
				{Name: "sort", Enum: []string{"total", "errors", "avgTime", "maxTime", "value"}, Description: "Default to total."},
				{Name: "limit", Type: "integer", Description: "Default to 50."},
			}, mcpLogFilterParams...),
			Handler: mcpLogsSummary,
		},
		MCPTool{
			Name:        "logs_stats",
			Description: "Total logs for each hour.",
			Route:       "GET /api/logs/stats",
			ReadOnly:    true,
			Params:      mcpLogFilterParams,
			Handler: func(c *MCPCall) (any, error) {
				filter, err := mcpLogFilter(c)
				if err != nil {
					return nil, err
				}
				res, err := c.Do(http.MethodGet, "/api/logs/stats", url.Values{"filter": {filter}}, nil)
				if err != nil {
					return nil, err
				}
				items, _ := res.([]any)
				mcpAddThaiTime(items, "date")
				return items, nil
			},
		},
		MCPTool{
			Name:        "log_get",
			Description: "Get a single log.",
			Route:       "GET /api/logs/{id}",
			ReadOnly:    true,
		},
		MCPTool{
			Name:        "logs_delete_all",
			Description: "Delete ALL logs.",
			Route:       "DELETE /api/logs",
			Confirm:     "=DELETE ALL LOGS",
		},
	)
}

func mcpLogsSearch(c *MCPCall) (any, error) {
	filter, err := mcpLogFilter(c)
	if err != nil {
		return nil, err
	}

	query := url.Values{"filter": {filter}, "sort": {"-created"}, "perPage": {"50"}}
	for _, name := range []string{"page", "perPage", "sort"} {
		if v := c.String(name); v != "" {
			query.Set(name, v)
		}
	}

	res, err := c.Do(http.MethodGet, "/api/logs", query, nil)
	if err != nil {
		return nil, err
	}

	if m, ok := res.(map[string]any); ok {
		items, _ := m["items"].([]any)
		mcpAddThaiTime(items, "created")
	}

	return res, nil
}

func mcpLogsSummary(c *MCPCall) (any, error) {
	filter, err := mcpLogFilter(c)
	if err != nil {
		return nil, err
	}

	limit := 50
	if v, ok := c.Args["limit"].(float64); ok && v >= 1 {
		limit = min(int(v), 1000)
	}

	order := "total DESC"
	switch sort := c.String("sort"); sort {
	case "errors", "avgTime", "maxTime":
		order = "[[" + sort + "]] DESC"
	case "value":
		order = "[[value]] ASC"
	}

	q := c.App.LogQuery().
		Select(
			mcpLogGroups[c.String("groupBy")]+" AS [[value]]",
			"COUNT(*) AS [[total]]",
			"COALESCE(SUM([[level]] >= 8 OR COALESCE(json_extract([[data]], '$.status'), 0) >= 400), 0) AS [[errors]]",
			"ROUND(COALESCE(AVG(json_extract([[data]], '$.execTime')), 0), 1) AS [[avgTime]]",
			"ROUND(COALESCE(MAX(json_extract([[data]], '$.execTime')), 0), 1) AS [[maxTime]]",
			"MIN([[created]]) AS [[first]]",
			"MAX([[created]]) AS [[last]]",
		).
		GroupBy("value").
		OrderBy(order).
		Limit(int64(limit)).
		WithContext(c.ctx)

	if filter != "" {
		expr, err := search.FilterData(filter).BuildExpr(search.NewSimpleFieldResolver(logFilterFields...))
		if err != nil {
			return nil, fmt.Errorf("invalid filter: %w", err)
		}
		q.AndWhere(expr)
	}

	var rows []struct {
		Value   *string        `db:"value"`
		First   types.DateTime `db:"first"`
		Last    types.DateTime `db:"last"`
		Total   int            `db:"total"`
		Errors  int            `db:"errors"`
		AvgTime float64        `db:"avgTime"`
		MaxTime float64        `db:"maxTime"`
	}
	if err := q.All(&rows); err != nil {
		return nil, err
	}

	result := make([]any, len(rows))
	for i, r := range rows {
		value := "(none)"
		if r.Value != nil {
			value = cutStr(*r.Value, 500)
		}
		result[i] = map[string]any{
			"value":     value,
			"total":     r.Total,
			"errors":    r.Errors,
			"avgTimeMs": r.AvgTime,
			"maxTimeMs": r.MaxTime,
			"firstThai": r.First.Time().In(mcpThaiTime).Format(mcpTimeLayout),
			"lastThai":  r.Last.Time().In(mcpThaiTime).Format(mcpTimeLayout),
		}
	}

	return result, nil
}

// mcpAddThaiTime adds "timeThai" to each item based on its UTC date key.
func mcpAddThaiTime(items []any, key string) {
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if dt, err := types.ParseDateTime(m[key]); err == nil && !dt.IsZero() {
			m["timeThai"] = dt.Time().In(mcpThaiTime).Format(mcpTimeLayout)
		}
	}
}

// mcpLogFilter converts the mcpLogFilterParams arguments into a PocketBase filter.
func mcpLogFilter(c *MCPCall) (string, error) {
	var parts []string

	quote := func(v string) string {
		return "'" + strings.ReplaceAll(v, "'", `\'`) + "'"
	}

	for _, p := range []struct{ name, op string }{{"since", ">="}, {"until", "<="}} {
		if v := c.String(p.name); v != "" {
			t, err := mcpParseTime(v, time.Now())
			if err != nil {
				return "", err
			}
			parts = append(parts, "created "+p.op+" "+quote(t.UTC().Format(types.DefaultDateLayout)))
		}
	}
	if v := c.String("text"); v != "" {
		parts = append(parts, "(message ~ "+quote(v)+" || data ~ "+quote(v)+")")
	}
	if v := c.String("level"); v != "" {
		parts = append(parts, "level >= "+strconv.Itoa(mcpLogLevels[v]))
	}
	if v := strings.ToLower(c.String("status")); v != "" {
		if v == "error" {
			parts = append(parts, "data.status >= 400")
		} else if n, err := strconv.Atoi(strings.TrimSuffix(v, "xx")); err != nil {
			return "", errors.New(`invalid status, must be a number, "4xx" or "error"`)
		} else if strings.HasSuffix(v, "xx") {
			parts = append(parts, fmt.Sprintf("(data.status >= %d && data.status < %d)", n*100, (n+1)*100))
		} else {
			parts = append(parts, fmt.Sprintf("data.status = %d", n))
		}
	}
	if v := c.String("method"); v != "" {
		parts = append(parts, "data.method = "+quote(strings.ToUpper(v)))
	}
	if v := c.String("url"); v != "" {
		parts = append(parts, "data.url ~ "+quote(v))
	}
	if v := c.String("user"); v != "" {
		if !c.App.Settings().Logs.LogAuthId {
			return "", errors.New("the logs don't contain the user ids because logs.logAuthId is disabled in the settings. Enable it (it applies only to new logs) or search by ip or text")
		}
		parts = append(parts, "data.authId = "+quote(v))
	}
	if v := c.String("ip"); v != "" {
		parts = append(parts, "(data.userIP = "+quote(v)+" || data.remoteIP = "+quote(v)+")")
	}
	if v, ok := c.Args["minTime"].(float64); ok {
		parts = append(parts, "data.execTime >= "+mcpString(v))
	}
	if v := c.String("filter"); v != "" {
		parts = append(parts, "("+v+")")
	}

	return strings.Join(parts, " && "), nil
}

// mcpParseTime parses a Thai time or a duration before now (e.g. "30m", "2h", "3d").
func mcpParseTime(v string, now time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)

	if days, ok := strings.CutSuffix(v, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, strings.Replace(v, " ", "T", 1)); err == nil {
		return t, nil
	}
	for _, layout := range []string{mcpTimeLayout, "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, strings.Replace(v, "T", " ", 1), mcpThaiTime); err == nil {
			return t, nil
		}
	}

	return time.Time{}, fmt.Errorf("invalid time %q", v)
}
