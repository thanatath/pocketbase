package apis

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/core/validators"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const (
	mcpParamKey    = "mcp" // the _params row id
	mcpTokenPrefix = "pbmcp_"
)

// localhost and the private networks
var mcpDefaultAllowedIPs = []string{"127.0.0.0/8", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}

// headers with the client IP that are usually set by the reverse proxies
var mcpProxyHeaders = []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP", "Fly-Client-IP"}

// ASCII only because the name is also sent as User-Agent header
var mcpTokenNameRegex = regexp.MustCompile(`^[\w \-.]+$`)

type mcpToken struct {
	Created     types.DateTime `json:"created"`
	Expires     types.DateTime `json:"expires"` // empty for no expiration
	Id          string         `json:"id"`
	Name        string         `json:"name"`
	Hash        string         `json:"hash"`
	SuperuserId string         `json:"superuserId"` // the superuser to act as
	ReadOnly    bool           `json:"readOnly"`
}

func (t mcpToken) isExpired() bool {
	return !t.Expires.IsZero() && t.Expires.Time().Before(time.Now())
}

type mcpConfig struct {
	AllowedIPs []string   `json:"allowedIPs"`
	Tokens     []mcpToken `json:"tokens"`
	Enabled    bool       `json:"enabled"`
}

// mcpConfigMu serializes the read-modify-write config changes.
var mcpConfigMu sync.Mutex

func loadMCPConfig(app core.App) (*mcpConfig, error) {
	param := &core.Param{}
	err := app.ModelQuery(param).Model(mcpParamKey, param)
	if errors.Is(err, sql.ErrNoRows) {
		return &mcpConfig{AllowedIPs: slices.Clone(mcpDefaultAllowedIPs), Tokens: []mcpToken{}}, nil
	}
	if err != nil {
		return nil, err
	}

	config := &mcpConfig{}
	return config, json.Unmarshal(param.Value, config)
}

func saveMCPConfig(app core.App, config *mcpConfig) error {
	raw, err := json.Marshal(config)
	if err != nil {
		return err
	}

	param := &core.Param{}
	err = app.ModelQuery(param).Model(mcpParamKey, param)
	if errors.Is(err, sql.ErrNoRows) {
		param.Id = mcpParamKey
		param.Created = types.NowDateTime()
	} else if err != nil {
		return err
	}

	param.Updated = types.NowDateTime()
	param.Value = raw

	return app.Save(param)
}

// blockedIP returns the first client IP that is not in the allowed list (or empty string if there is none).
//
// Behind a reverse proxy all requests look like they are coming from the proxy local IP.
// To prevent exposing the MCP server to the internet because of a missing (or too permissive)
// "Trusted proxy" setting, the IPs from all common proxy headers must be allowed too.
func (c *mcpConfig) blockedIP(e *core.RequestEvent) string {
	ips := []string{e.RealIP()}
	for _, h := range mcpProxyHeaders {
		for _, v := range e.Request.Header.Values(h) {
			ips = append(ips, strings.Split(v, ",")...)
		}
	}

	for _, ip := range ips {
		addr, err := netip.ParseAddr(strings.TrimSpace(ip))
		if err != nil {
			return "(invalid)"
		}
		addr = addr.Unmap()
		if !isIPInList(c.AllowedIPs, addr.String()) {
			return addr.String()
		}
	}

	return ""
}

func (c *mcpConfig) findToken(raw string) (mcpToken, bool) {
	if !strings.HasPrefix(raw, mcpTokenPrefix) {
		return mcpToken{}, false
	}

	hash := security.SHA256(raw)
	for _, t := range c.Tokens {
		if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(hash)) == 1 {
			return t, !t.isExpired()
		}
	}

	return mcpToken{}, false
}

// -------------------------------------------------------------------

func (s *mcpServer) settingsView(e *core.RequestEvent) error {
	config, err := loadMCPConfig(e.App)
	if err != nil {
		return e.InternalServerError("Failed to load the MCP settings.", err)
	}

	return e.JSON(http.StatusOK, s.settingsResponse(e, config))
}

func (s *mcpServer) settingsResponse(e *core.RequestEvent, config *mcpConfig) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()

	// note: the hash is intentionally not returned
	tokens := make([]map[string]any, len(config.Tokens))
	for i, t := range config.Tokens {
		tokens[i] = map[string]any{
			"id":       t.Id,
			"name":     t.Name,
			"readOnly": t.ReadOnly,
			"created":  t.Created,
			"expires":  t.Expires,
			"expired":  t.isExpired(),
		}
		if seen, ok := s.lastSeen[t.Id]; ok {
			tokens[i]["lastSeen"] = seen
		}
	}

	blockedIP := config.blockedIP(e)
	currentIP := blockedIP
	if currentIP == "" {
		if addr, err := netip.ParseAddr(e.RealIP()); err == nil {
			currentIP = addr.Unmap().String()
		}
	}

	host, _, _ := net.SplitHostPort(s.addr)
	hostIP, _ := netip.ParseAddr(host)

	return map[string]any{
		"enabled":    config.Enabled,
		"allowedIPs": append([]string{}, config.AllowedIPs...),
		"tokens":     tokens,
		"status": map[string]any{
			"currentIP":        currentIP,
			"currentIPAllowed": blockedIP == "",
			"localOnly":        host == "localhost" || hostIP.IsLoopback(), // other machines cannot connect at all
			"totalTools":       len(s.availableTools(false)),
			"totalReadTools":   len(s.availableTools(true)),
			"missingRoutes":    MCPMissingRoutes(s.router.Routes()),
			"lastBlocked":      s.lastBlocked,
		},
	}
}

func (s *mcpServer) settingsUpdate(e *core.RequestEvent) error {
	form := struct {
		Enabled    *bool     `json:"enabled"`
		AllowedIPs *[]string `json:"allowedIPs"`
	}{}
	if err := e.BindBody(&form); err != nil {
		return e.BadRequestError("An error occurred while loading the submitted data.", err)
	}

	mcpConfigMu.Lock()
	defer mcpConfigMu.Unlock()

	config, err := loadMCPConfig(e.App)
	if err != nil {
		return e.InternalServerError("Failed to load the MCP settings.", err)
	}

	if form.Enabled != nil {
		config.Enabled = *form.Enabled
	}
	if form.AllowedIPs != nil {
		config.AllowedIPs = *form.AllowedIPs
	}

	for _, ip := range config.AllowedIPs {
		if ip == "" || validators.IPOrSubnet(ip) != nil {
			return e.BadRequestError("Invalid allowed networks.", validation.Errors{
				"allowedIPs": validation.NewError("validation_invalid_ip_or_subnet", `"`+ip+`" is not a valid IP or subnet.`),
			})
		}
	}
	if len(config.AllowedIPs) == 0 {
		return e.BadRequestError("Invalid allowed networks.", validation.Errors{
			"allowedIPs": validation.NewError("validation_required", "At least one IP or subnet is required."),
		})
	}

	if err := saveMCPConfig(e.App, config); err != nil {
		return e.BadRequestError("Failed to save the MCP settings.", err)
	}

	return e.JSON(http.StatusOK, s.settingsResponse(e, config))
}

func (s *mcpServer) tokenCreate(e *core.RequestEvent) error {
	form := struct {
		Name     string `json:"name"`
		Days     int    `json:"days"` // 0 for no expiration
		ReadOnly bool   `json:"readOnly"`
	}{ReadOnly: true}
	if err := e.BindBody(&form); err != nil {
		return e.BadRequestError("An error occurred while loading the submitted data.", err)
	}

	form.Name = strings.TrimSpace(form.Name)
	err := validation.Errors{
		"name": validation.Validate(form.Name, validation.Required, validation.Length(1, 50), validation.Match(mcpTokenNameRegex)),
		"days": validation.Validate(form.Days, validation.Min(0), validation.Max(3650)),
	}.Filter()
	if err != nil {
		return e.BadRequestError("An error occurred while validating the submitted data.", err)
	}

	mcpConfigMu.Lock()
	defer mcpConfigMu.Unlock()

	config, err := loadMCPConfig(e.App)
	if err != nil {
		return e.InternalServerError("Failed to load the MCP settings.", err)
	}

	raw := mcpTokenPrefix + security.RandomString(40)

	token := mcpToken{
		Id:          security.RandomString(15),
		Name:        form.Name,
		Hash:        security.SHA256(raw),
		SuperuserId: e.Auth.Id,
		ReadOnly:    form.ReadOnly,
		Created:     types.NowDateTime(),
	}
	if form.Days > 0 {
		token.Expires = token.Created.AddDate(0, 0, form.Days)
	}

	config.Tokens = append(config.Tokens, token)

	if err := saveMCPConfig(e.App, config); err != nil {
		return e.BadRequestError("Failed to save the MCP token.", err)
	}

	// note: this is the only time when the raw token is available
	return e.JSON(http.StatusOK, map[string]any{
		"id":       token.Id,
		"name":     token.Name,
		"readOnly": token.ReadOnly,
		"token":    raw,
	})
}

func (s *mcpServer) tokenDelete(e *core.RequestEvent) error {
	mcpConfigMu.Lock()
	defer mcpConfigMu.Unlock()

	config, err := loadMCPConfig(e.App)
	if err != nil {
		return e.InternalServerError("Failed to load the MCP settings.", err)
	}

	id := e.Request.PathValue("id")
	total := len(config.Tokens)
	config.Tokens = slices.DeleteFunc(config.Tokens, func(t mcpToken) bool { return t.Id == id })
	if len(config.Tokens) == total {
		return e.NotFoundError("Missing MCP token.", nil)
	}

	if err := saveMCPConfig(e.App, config); err != nil {
		return e.BadRequestError("Failed to delete the MCP token.", err)
	}

	return e.NoContent(http.StatusNoContent)
}
