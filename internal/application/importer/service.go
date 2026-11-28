package importer

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// ==================== TOML Parse Types ====================

type tomlFrpClientConfig struct {
	ServerAddr string                   `toml:"serverAddr"`
	ServerPort int                      `toml:"serverPort"`
	User       string                   `toml:"user"`
	Auth       tomlAuthConfig           `toml:"auth"`
	Log        tomlLogConfig            `toml:"log"`
	Transport  tomlTransportConfig      `toml:"transport"`
	Metadatas  map[string]string        `toml:"metadatas"`
	Proxies    []tomlProxyConfig        `toml:"proxies"`
	Visitors   []map[string]interface{} `toml:"visitors"`
}

type tomlAuthConfig struct {
	Method string `toml:"method"`
	Token  string `toml:"token"`
}

type tomlLogConfig struct {
	Level   string `toml:"level"`
	MaxDays int    `toml:"maxDays"`
}

type tomlTransportConfig struct {
	Protocol string        `toml:"protocol"`
	ProxyURL string        `toml:"proxyURL"`
	TLS      tomlTLSConfig `toml:"tls"`
}

type tomlTLSConfig struct {
	Enable                    bool   `toml:"enable"`
	DisableCustomTLSFirstByte bool   `toml:"disableCustomTLSFirstByte"`
	ServerName                string `toml:"serverName"`
	CertFile                  string `toml:"certFile"`
	KeyFile                   string `toml:"keyFile"`
	TrustedCaFile             string `toml:"trustedCaFile"`
}

type tomlProxyConfig struct {
	Name          string                 `toml:"name"`
	Type          string                 `toml:"type"`
	LocalIP       string                 `toml:"localIP"`
	LocalPort     int                    `toml:"localPort"`
	RemotePort    int                    `toml:"remotePort"`
	Subdomain     string                 `toml:"subdomain"`
	CustomDomains []string               `toml:"customDomains"`
	Transport     map[string]interface{} `toml:"transport"`
}

// ==================== Normalized Import Config ====================

// importConfig is the shared result of parsing TOML or a frpc-desktop link.
type importConfig struct {
	serverAddr string
	serverPort int
	user       string
	authMethod string
	authToken  string
	logLevel   string
	logMaxDays int
	protocol   string
	proxyURL   string
	tls        tomlTLSConfig
	metadatas  map[string]string
	proxies    []tomlProxyConfig
	warnings   []string
}

func (c *importConfig) authMap() map[string]interface{} {
	return map[string]interface{}{
		"method": c.authMethod,
		"token":  c.authToken,
	}
}

func (c *importConfig) transportMap() map[string]interface{} {
	return map[string]interface{}{
		"protocol": c.protocol,
		"proxyURL": c.proxyURL,
		"tls": map[string]interface{}{
			"enable":                    c.tls.Enable,
			"disableCustomTLSFirstByte": c.tls.DisableCustomTLSFirstByte,
			"serverName":                c.tls.ServerName,
			"certFile":                  c.tls.CertFile,
			"keyFile":                   c.tls.KeyFile,
			"trustedCaFile":             c.tls.TrustedCaFile,
		},
	}
}

// ValidationError marks user input problems that handlers must report as 400.
type ValidationError struct {
	message string
}

func (e *ValidationError) Error() string {
	return e.message
}

func newValidationError(format string, args ...interface{}) error {
	return &ValidationError{message: fmt.Sprintf(format, args...)}
}

// ==================== API Data Types ====================

type ParseImportRequest struct {
	TomlContent string `json:"tomlContent"`
	LinkContent string `json:"linkContent"`
}

// ParseTomlRequest is kept as an alias for callers written before link import.
type ParseTomlRequest = ParseImportRequest

type ImportServerInfo struct {
	Name        string                 `json:"name"`
	ServerAddr  string                 `json:"serverAddr"`
	ServerPort  int                    `json:"serverPort"`
	User        string                 `json:"user"`
	Auth        map[string]interface{} `json:"auth"`
	Log         map[string]interface{} `json:"log"`
	Transport   map[string]interface{} `json:"transport"`
	Metadatas   map[string]string      `json:"metadatas"`
	IsDuplicate bool                   `json:"isDuplicate"`
	ExistingId  string                 `json:"existingId"`
}

type ImportProxyInfo struct {
	Name          string                 `json:"name"`
	Type          string                 `json:"type"`
	LocalIP       string                 `json:"localIP"`
	LocalPort     int                    `json:"localPort"`
	RemotePort    int                    `json:"remotePort"`
	Subdomain     string                 `json:"subdomain"`
	CustomDomains []string               `json:"customDomains"`
	Transport     map[string]interface{} `json:"transport"`
	IsDuplicate   bool                   `json:"isDuplicate"`
	ExistingId    string                 `json:"existingId"`
}

type ImportPreviewResponse struct {
	Server   ImportServerInfo  `json:"server"`
	Proxies  []ImportProxyInfo `json:"proxies"`
	Warnings []string          `json:"warnings"`
}

type ProxyImportOption struct {
	Name      string `json:"name"`
	Import    bool   `json:"import"`
	Overwrite bool   `json:"overwrite"`
}

type ExecuteImportRequest struct {
	TomlContent     string              `json:"tomlContent"`
	LinkContent     string              `json:"linkContent"`
	ServerName      string              `json:"serverName"`
	ImportServer    bool                `json:"importServer"`
	OverwriteServer bool                `json:"overwriteServer"`
	Proxies         []ProxyImportOption `json:"proxies"`
}

type ImportResult struct {
	ServerImported  bool   `json:"serverImported"`
	ServerID        string `json:"serverId"`
	ProxiesImported int    `json:"proxiesImported"`
	ProxiesSkipped  int    `json:"proxiesSkipped"`
}

// ==================== Service ====================

type Service struct {
	app core.App
}

func NewService(app core.App) *Service {
	return &Service{app: app}
}

// Parse validates one import source and builds the preview shown before writes.
func (s *Service) Parse(req *ParseImportRequest) (*ImportPreviewResponse, error) {
	cfg, err := parseImportSource(req.TomlContent, req.LinkContent)
	if err != nil {
		return nil, err
	}
	return s.buildPreview(cfg)
}

// ParseToml keeps the original method available for TOML-only callers.
func (s *Service) ParseToml(req *ParseTomlRequest) (*ImportPreviewResponse, error) {
	return s.Parse(req)
}

func parseImportSource(tomlContent, linkContent string) (*importConfig, error) {
	hasTOML := strings.TrimSpace(tomlContent) != ""
	hasLink := strings.TrimSpace(linkContent) != ""

	if hasTOML && hasLink {
		return nil, newValidationError("不能同时提供 TOML 和链接内容")
	}
	if hasLink {
		return parseLinkContent(linkContent)
	}
	if hasTOML {
		return parseTOMLContent(tomlContent)
	}
	return nil, newValidationError("导入内容不能为空")
}

func parseTOMLContent(content string) (*importConfig, error) {
	var raw tomlFrpClientConfig
	if err := toml.Unmarshal([]byte(content), &raw); err != nil {
		return nil, tomlValidationError(err)
	}
	if len(raw.Visitors) > 0 {
		return nil, newValidationError("不支持 visitors 配置，请先移除 [[visitors]] 后再导入")
	}
	return normalizeTOMLConfig(&raw), nil
}

// tomlValidationError reports the position without echoing source lines that
// may contain tokens.
func tomlValidationError(err error) error {
	var decodeErr *toml.DecodeError
	if errors.As(err, &decodeErr) {
		row, column := decodeErr.Position()
		return newValidationError("TOML 解析失败: 第 %d 行第 %d 列", row, column)
	}
	return newValidationError("TOML 解析失败")
}

func normalizeTOMLConfig(raw *tomlFrpClientConfig) *importConfig {
	serverPort := raw.ServerPort
	if serverPort == 0 {
		serverPort = 7000
	}
	logLevel := raw.Log.Level
	if logLevel == "" {
		logLevel = "info"
	}
	logMaxDays := raw.Log.MaxDays
	if logMaxDays == 0 {
		logMaxDays = 3
	}
	protocol := raw.Transport.Protocol
	if protocol == "" {
		protocol = "tcp"
	}
	metadatas := raw.Metadatas
	if metadatas == nil {
		metadatas = map[string]string{}
	}

	return &importConfig{
		serverAddr: raw.ServerAddr,
		serverPort: serverPort,
		user:       raw.User,
		authMethod: raw.Auth.Method,
		authToken:  raw.Auth.Token,
		logLevel:   logLevel,
		logMaxDays: logMaxDays,
		protocol:   protocol,
		proxyURL:   raw.Transport.ProxyURL,
		tls:        raw.Transport.TLS,
		metadatas:  metadatas,
		proxies:    raw.Proxies,
	}
}

func (s *Service) buildPreview(cfg *importConfig) (*ImportPreviewResponse, error) {
	// Check if server already exists (by addr + port)
	var existingServerId string
	var serverDuplicate bool
	var existingServerRow struct {
		Id string `db:"id"`
	}
	err := s.app.DB().
		Select("id").
		From("fh_servers").
		Where(dbx.HashExp{
			"serverAddr": cfg.serverAddr,
			"serverPort": cfg.serverPort,
		}).
		One(&existingServerRow)
	if err == nil {
		serverDuplicate = true
		existingServerId = existingServerRow.Id
	}

	serverInfo := ImportServerInfo{
		Name:        fmt.Sprintf("%s:%d", cfg.serverAddr, cfg.serverPort),
		ServerAddr:  cfg.serverAddr,
		ServerPort:  cfg.serverPort,
		User:        cfg.user,
		Auth:        cfg.authMap(),
		Log:         map[string]interface{}{"level": cfg.logLevel, "maxDays": cfg.logMaxDays},
		Transport:   cfg.transportMap(),
		Metadatas:   cfg.metadatas,
		IsDuplicate: serverDuplicate,
		ExistingId:  existingServerId,
	}

	// Build proxy infos with duplicate detection
	proxies := make([]ImportProxyInfo, 0, len(cfg.proxies))
	for _, p := range cfg.proxies {
		proxyType := p.Type
		if proxyType == "" {
			proxyType = "tcp"
		}
		customDomains := p.CustomDomains
		if customDomains == nil {
			customDomains = []string{}
		}
		proxyTransport := p.Transport
		if proxyTransport == nil {
			proxyTransport = map[string]interface{}{}
		}

		proxyInfo := ImportProxyInfo{
			Name:          p.Name,
			Type:          proxyType,
			LocalIP:       p.LocalIP,
			LocalPort:     p.LocalPort,
			RemotePort:    p.RemotePort,
			Subdomain:     p.Subdomain,
			CustomDomains: customDomains,
			Transport:     proxyTransport,
		}

		// Check proxy duplicate: only meaningful if server already exists
		if serverDuplicate && existingServerId != "" {
			var existingProxyRow struct {
				Id string `db:"id"`
			}
			perr := s.app.DB().
				Select("id").
				From("fh_proxies").
				Where(dbx.HashExp{
					"name":     p.Name,
					"serverId": existingServerId,
				}).
				One(&existingProxyRow)
			if perr == nil {
				proxyInfo.IsDuplicate = true
				proxyInfo.ExistingId = existingProxyRow.Id
			}
		}

		proxies = append(proxies, proxyInfo)
	}

	return &ImportPreviewResponse{
		Server:   serverInfo,
		Proxies:  proxies,
		Warnings: cfg.warnings,
	}, nil
}

func (s *Service) ExecuteImport(req *ExecuteImportRequest) (*ImportResult, error) {
	cfg, err := parseImportSource(req.TomlContent, req.LinkContent)
	if err != nil {
		return nil, err
	}

	result := &ImportResult{}

	err = s.app.RunInTransaction(func(txApp core.App) error {
		serverId, err := s.handleServerImport(txApp, cfg, req, result)
		if err != nil {
			return err
		}
		if serverId == "" {
			return nil
		}
		return s.handleProxyImport(txApp, cfg.proxies, serverId, req.Proxies, result)
	})

	if err != nil {
		return nil, err
	}
	return result, nil
}

// handleServerImport creates or updates a server record and returns its ID.
// Returns empty string if server import was skipped.
func (s *Service) handleServerImport(
	txApp core.App,
	cfg *importConfig,
	req *ExecuteImportRequest,
	result *ImportResult,
) (string, error) {
	var existingServerRow struct {
		Id string `db:"id"`
	}
	serverExists := false
	existErr := txApp.DB().
		Select("id").
		From("fh_servers").
		Where(dbx.HashExp{
			"serverAddr": cfg.serverAddr,
			"serverPort": cfg.serverPort,
		}).
		One(&existingServerRow)
	if existErr == nil {
		serverExists = true
	}

	// Server exists but we're not importing: use existing ID for proxies
	if serverExists && !req.ImportServer {
		result.ServerID = existingServerRow.Id
		return existingServerRow.Id, nil
	}

	// Not importing server and it doesn't exist: skip
	if !req.ImportServer {
		return "", nil
	}

	serverName := req.ServerName
	if serverName == "" {
		serverName = fmt.Sprintf("%s:%d", cfg.serverAddr, cfg.serverPort)
	}

	authJSON, _ := json.Marshal(cfg.authMap())
	logJSON, _ := json.Marshal(map[string]interface{}{
		"level":   cfg.logLevel,
		"maxDays": cfg.logMaxDays,
	})
	transportJSON, _ := json.Marshal(cfg.transportMap())
	metadatasJSON, _ := json.Marshal(cfg.metadatas)

	serversCollection, err := txApp.FindCollectionByNameOrId("fh_servers")
	if err != nil {
		return "", fmt.Errorf("找不到服务器集合: %w", err)
	}

	var serverRecord *core.Record
	if serverExists && req.OverwriteServer {
		serverRecord, err = txApp.FindRecordById(serversCollection, existingServerRow.Id)
		if err != nil {
			return "", fmt.Errorf("查找已有服务器失败: %w", err)
		}
	} else if serverExists && !req.OverwriteServer {
		result.ServerImported = false
		result.ServerID = existingServerRow.Id
		return existingServerRow.Id, nil
	} else {
		serverRecord = core.NewRecord(serversCollection)
	}

	serverRecord.Set("serverName", serverName)
	serverRecord.Set("serverAddr", cfg.serverAddr)
	serverRecord.Set("serverPort", cfg.serverPort)
	serverRecord.Set("user", cfg.user)
	serverRecord.Set("serverVersion", "built-in")
	serverRecord.Set("auth", string(authJSON))
	serverRecord.Set("log", string(logJSON))
	serverRecord.Set("transport", string(transportJSON))
	serverRecord.Set("metadatas", string(metadatasJSON))
	serverRecord.Set("bootStatus", "stopped")
	serverRecord.Set("autoConnection", false)
	serverRecord.Set("description", "")

	if err := txApp.Save(serverRecord); err != nil {
		return "", fmt.Errorf("保存服务器失败: %w", err)
	}

	result.ServerImported = true
	result.ServerID = serverRecord.Id
	return serverRecord.Id, nil
}

// handleProxyImport creates or updates proxy records under the given server.
func (s *Service) handleProxyImport(
	txApp core.App,
	proxies []tomlProxyConfig,
	serverId string,
	proxyOpts []ProxyImportOption,
	result *ImportResult,
) error {
	proxyOptMap := proxyOptionsByConfig(proxies, proxyOpts)

	proxiesCollection, err := txApp.FindCollectionByNameOrId("fh_proxies")
	if err != nil {
		return fmt.Errorf("找不到代理集合: %w", err)
	}

	for _, p := range proxies {
		opt, ok := proxyOptMap[p.Name]
		if !ok || !opt.Import {
			result.ProxiesSkipped++
			continue
		}

		var existingProxyRow struct {
			Id string `db:"id"`
		}
		proxyExistsErr := txApp.DB().
			Select("id").
			From("fh_proxies").
			Where(dbx.HashExp{
				"name":     p.Name,
				"serverId": serverId,
			}).
			One(&existingProxyRow)

		var proxyRecord *core.Record
		if proxyExistsErr == nil && opt.Overwrite {
			proxyRecord, err = txApp.FindRecordById(proxiesCollection, existingProxyRow.Id)
			if err != nil {
				return fmt.Errorf("查找已有代理 %s 失败: %w", p.Name, err)
			}
		} else if proxyExistsErr == nil && !opt.Overwrite {
			result.ProxiesSkipped++
			continue
		} else {
			proxyRecord = core.NewRecord(proxiesCollection)
		}

		proxyType := p.Type
		if proxyType == "" {
			proxyType = "tcp"
		}
		customDomains := p.CustomDomains
		if customDomains == nil {
			customDomains = []string{}
		}
		customDomainsJSON, _ := json.Marshal(customDomains)

		proxyTransport := p.Transport
		if proxyTransport == nil {
			proxyTransport = map[string]interface{}{}
		}
		proxyTransportJSON, _ := json.Marshal(proxyTransport)

		proxyRecord.Set("name", p.Name)
		proxyRecord.Set("proxyType", proxyType)
		proxyRecord.Set("serverId", serverId)
		proxyRecord.Set("localIP", p.LocalIP)
		proxyRecord.Set("localPort", p.LocalPort)
		proxyRecord.Set("remotePort", p.RemotePort)
		proxyRecord.Set("subdomain", p.Subdomain)
		proxyRecord.Set("customDomains", string(customDomainsJSON))
		proxyRecord.Set("transport", string(proxyTransportJSON))
		proxyRecord.Set("status", "enabled")
		proxyRecord.Set("bootStatus", "offline")
		proxyRecord.Set("description", "")

		if err := txApp.Save(proxyRecord); err != nil {
			return fmt.Errorf("保存代理 %s 失败: %w", p.Name, err)
		}
		result.ProxiesImported++
	}

	return nil
}

// proxyOptionsByConfig treats an omitted proxies list as "import everything".
// An explicitly empty list means the user selected none.
func proxyOptionsByConfig(
	proxies []tomlProxyConfig,
	proxyOpts []ProxyImportOption,
) map[string]ProxyImportOption {
	proxyOptMap := make(map[string]ProxyImportOption, len(proxies))
	if proxyOpts == nil {
		for _, p := range proxies {
			proxyOptMap[p.Name] = ProxyImportOption{Name: p.Name, Import: true}
		}
		return proxyOptMap
	}
	for _, opt := range proxyOpts {
		proxyOptMap[opt.Name] = opt
	}
	return proxyOptMap
}
