package apis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	mcpSQLMaxRows = 1000
	mcpSQLTimeout = 30 * time.Second
)

var (
	mcpSQLStartRegex = regexp.MustCompile(`(?i)^\s*(SELECT|WITH|EXPLAIN|VALUES)\b`)

	// tables with app secrets and the ways to bypass the views from mcpHideSecrets
	mcpSQLSecretRegex = regexp.MustCompile(`(?i)(_params|_collections|_mfas|_otps|sqlite_dbpage|\bmain\b)`)
)

func init() {
	RegisterMCPTools(
		MCPTool{
			Name:        "sql_query",
			Description: `Run a read-only SQLite query on the records (database "data", one table for each collection) or on the logs (database "logs", table _logs with id, created, level, message, data as JSON). Max 1000 rows. Dates are in UTC.`,
			ReadOnly:    true,
			Params: []MCPParam{
				{Name: "query", Required: true},
				{Name: "database", Enum: []string{"data", "logs"}, Description: "Default to data."},
			},
			Handler: mcpSQLQuery,
		},
		MCPTool{
			Name:        "sql_execute",
			Description: "Run a SQL query that changes data. It skips all validations and hooks so prefer the record and collection tools. For reading use sql_query.",
			Route:       "POST /api/sql",
			Body:        runSQLForm{},
			Params:      []MCPParam{{Name: "query", Required: true}},
			Confirm:     "=EXECUTE",
		},
	)
}

// mcpSQLQuery executes a query with a separate read-only connection
// because checking only the query text is not enough (e.g. "WITH ... DELETE").
func mcpSQLQuery(c *MCPCall) (any, error) {
	query := strings.TrimRight(c.String("query"), "; \n\r\t")

	if !mcpSQLStartRegex.MatchString(query) {
		return nil, errors.New("only SELECT queries are allowed")
	}
	if strings.Contains(query, ";") {
		return nil, errors.New("only a single query is allowed (for a semicolon in text use char(59))")
	}
	if mcpSQLSecretRegex.MatchString(query) {
		return nil, errors.New("_params, _collections, _mfas, _otps, sqlite_dbpage and the word \"main\" are not allowed. For the schema use collections_list")
	}

	file := "data.db"
	if c.String("database") == "logs" {
		file = "auxiliary.db"
	}

	path, err := filepath.Abs(filepath.Join(c.App.DataDir(), file))
	if err != nil {
		return nil, err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // windows drive
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}

	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(c.ctx, mcpSQLTimeout)
	defer cancel()

	// the temp views are available only in the connection that created them
	db.SetMaxOpenConns(1)

	if file == "data.db" {
		if err := mcpHideSecrets(ctx, c.App, db); err != nil {
			return nil, err
		}
	}
	if _, err := db.ExecContext(ctx, "PRAGMA query_only = 1"); err != nil {
		return nil, err
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	result := [][]any{}
	truncated := false
	for rows.Next() {
		if len(result) >= mcpSQLMaxRows {
			truncated = true
			break
		}

		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}

		for i, v := range values {
			switch v := v.(type) {
			case []byte:
				values[i] = string(v)
			case time.Time:
				values[i] = v.UTC().Format("2006-01-02 15:04:05.000Z")
			}
		}

		result = append(result, values)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read the rows: %w", err)
	}

	return map[string]any{"columns": columns, "rows": result, "truncated": truncated}, nil
}

// mcpHideSecrets shadows the tables with user credentials with temp views
// that don't have the credentials columns.
//
// Masking the result columns is not enough because they can be renamed by the query.
func mcpHideSecrets(ctx context.Context, app core.App, db *sql.DB) error {
	collections, err := app.FindAllCollections()
	if err != nil {
		return err
	}

	for _, collection := range collections {
		columns := []string{}
		hidden := false
		for _, f := range collection.Fields {
			if f.Type() == core.FieldTypePassword || (collection.IsAuth() && f.GetName() == core.FieldNameTokenKey) {
				hidden = true
			} else {
				columns = append(columns, `"`+f.GetName()+`"`)
			}
		}
		if !hidden {
			continue
		}

		_, err := db.ExecContext(ctx, fmt.Sprintf(
			`CREATE TEMP VIEW "%s" AS SELECT %s FROM main."%s"`,
			collection.Name, strings.Join(columns, ","), collection.Name,
		))
		if err != nil {
			return err
		}
	}

	return nil
}
