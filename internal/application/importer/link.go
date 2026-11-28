package importer

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Configuration links are produced by Frpc-Desktop's Copy link action.
// Provenance: https://github.com/luckjiawei/frpc-desktop/blob/main/src/utils/configLink.ts
// (commit 24c67de9845fd62b3ef6b8fdd00a48aa16f07c69). The link is
// "frp://" + standard Base64(JSON) with server-level settings only; local TLS
// file paths are stripped and proxies are never included.
const (
	LinkPrefix        = "frp://"
	MaxImportLinkSize = 64 * 1024
)

type linkPayload struct {
	Multiuser  bool              `json:"multiuser"`
	User       string            `json:"user"`
	ServerAddr string            `json:"serverAddr"`
	ServerPort int               `json:"serverPort"`
	Auth       linkAuthPayload   `json:"auth"`
	Transport  linkTransport     `json:"transport"`
	Metadatas  map[string]string `json:"metadatas"`
}

type linkAuthPayload struct {
	Method string `json:"method"`
	Token  string `json:"token"`
}

type linkTransport struct {
	Protocol string        `json:"protocol"`
	TLS      tomlTLSConfig `json:"tls"`
}

var linkAllowedFields = map[string]struct{}{
	"multiuser":  {},
	"user":       {},
	"serverAddr": {},
	"serverPort": {},
	"auth":       {},
	"transport":  {},
	"metadatas":  {},
}

// parseLinkContent decodes a Frpc-Desktop configuration link into the same
// normalized config used by the TOML importer. Server-only links carry no
// proxy definitions.
func parseLinkContent(link string) (*importConfig, error) {
	value := strings.TrimSpace(link)
	if value == "" {
		return nil, newValidationError("链接内容不能为空")
	}
	if len(value) > MaxImportLinkSize {
		return nil, newValidationError("链接内容超过 %d 字节限制", MaxImportLinkSize)
	}
	if !strings.HasPrefix(value, LinkPrefix) {
		return nil, newValidationError("链接必须以 frp:// 开头")
	}

	data, err := decodeLinkBase64(value[len(LinkPrefix):])
	if err != nil {
		return nil, newValidationError("链接 Base64 内容无效")
	}

	var payload linkPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, newValidationError("链接内容不是有效的 JSON 或字段类型不正确")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return nil, newValidationError("链接内容必须是 JSON 对象")
	}

	warnings := unknownLinkFieldWarnings(raw)
	cfg, err := normalizeLinkPayload(&payload)
	if err != nil {
		return nil, err
	}
	cfg.warnings = warnings
	return cfg, nil
}

func decodeLinkBase64(encoded string) ([]byte, error) {
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, encoding := range encodings {
		if data, err := encoding.DecodeString(encoded); err == nil {
			return data, nil
		}
	}
	return nil, fmt.Errorf("invalid base64")
}

func unknownLinkFieldWarnings(raw map[string]json.RawMessage) []string {
	unknown := make([]string, 0)
	for field := range raw {
		if _, ok := linkAllowedFields[field]; !ok {
			unknown = append(unknown, field)
		}
	}
	sort.Strings(unknown)

	warnings := make([]string, 0, len(unknown))
	for _, field := range unknown {
		// Only the field name is exposed; values may contain credentials.
		warnings = append(warnings, fmt.Sprintf("链接中的未知字段 %q 已忽略", field))
	}
	return warnings
}

func normalizeLinkPayload(payload *linkPayload) (*importConfig, error) {
	serverAddr := strings.TrimSpace(payload.ServerAddr)
	if serverAddr == "" {
		return nil, newValidationError("链接缺少有效的 serverAddr")
	}
	if payload.ServerPort < 1 || payload.ServerPort > 65535 {
		return nil, newValidationError("链接的 serverPort 必须在 1-65535 之间")
	}

	protocol := payload.Transport.Protocol
	if protocol == "" {
		protocol = "tcp"
	}
	metadatas := payload.Metadatas
	if metadatas == nil {
		metadatas = map[string]string{}
	}

	return &importConfig{
		serverAddr: serverAddr,
		serverPort: payload.ServerPort,
		user:       payload.User,
		authMethod: payload.Auth.Method,
		authToken:  payload.Auth.Token,
		logLevel:   "info",
		logMaxDays: 3,
		protocol:   protocol,
		tls:        payload.Transport.TLS,
		metadatas:  metadatas,
	}, nil
}
