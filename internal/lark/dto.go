package lark

import (
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// AppDTO is the API view of a Lark app. Secret columns are reduced to presence
// booleans and are never serialized.
type AppDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	AppID        string `json:"app_id"`
	Mode         string `json:"mode"`
	Brand        string `json:"brand"`
	UseForLogin  bool   `json:"use_for_login"`
	DefaultAgent string `json:"default_agent_id,omitempty"`

	DefaultAgentName string `json:"default_agent_name,omitempty"`
	BotName          string `json:"bot_name"`
	BotOpenID        string `json:"bot_open_id"`
	Enabled          bool   `json:"enabled"`
	Status           string `json:"status"`
	StatusDetail     string `json:"status_detail"`

	RedirectURL    string   `json:"redirect_url"`
	RequiredScopes []string `json:"required_scopes"`
	EventKeys      []string `json:"event_keys"`

	HasAppSecret         bool `json:"has_app_secret"`
	HasVerificationToken bool `json:"has_verification_token"`
	HasEncryptKey        bool `json:"has_encrypt_key"`

	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// LoginAppDTO is returned with the shared app id when available.
type LoginAppDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	AppID       string `json:"app_id"`
	Brand       string `json:"brand"`
	RedirectURL string `json:"redirect_url"`
}

func (s *Service) dto(app domain.LarkApp, agentNames map[string]string, status, detail string) AppDTO {
	mode := app.Mode
	if mode == "" {
		mode = domain.LarkAppModeWS
	}
	brand := app.Brand
	if brand == "" {
		brand = "feishu"
	}
	d := AppDTO{
		ID:                   app.ID,
		Name:                 app.Name,
		AppID:                app.AppID,
		Mode:                 mode,
		Brand:                brand,
		UseForLogin:          app.UseForLogin,
		DefaultAgent:         app.DefaultAgentID,
		BotName:              app.BotName,
		BotOpenID:            app.BotOpenID,
		Enabled:              app.Enabled,
		Status:               status,
		StatusDetail:         detail,
		RedirectURL:          s.cfg.LarkRedirectURL(),
		RequiredScopes:       append([]string(nil), RequiredScopes...),
		EventKeys:            append([]string(nil), EventKeys...),
		HasAppSecret:         app.AppSecretEnc != "",
		HasVerificationToken: app.VerificationTokenEnc != "",
		HasEncryptKey:        app.EncryptKeyEnc != "",
		CreatedAt:            formatTime(app.CreatedAt),
		UpdatedAt:            formatTime(app.UpdatedAt),
	}
	if d.DefaultAgent != "" && agentNames != nil {
		d.DefaultAgentName = agentNames[d.DefaultAgent]
	}
	if d.Status == "" {
		d.Status = domain.LarkAppStatusInactive
	}
	return d
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// createAppRequest is the POST /api/lark/apps body.
type createAppRequest struct {
	Name              string `json:"name"`
	AppID             string `json:"app_id"`
	AppSecret         string `json:"app_secret"`
	Mode              string `json:"mode"`
	Brand             string `json:"brand"`
	VerificationToken string `json:"verification_token"`
	EncryptKey        string `json:"encrypt_key"`
	UseForLogin       bool   `json:"use_for_login"`
	DefaultAgentID    string `json:"default_agent_id"`
	Enabled           *bool  `json:"enabled"`
}

// updateAppRequest is the PATCH /api/lark/apps/{id} body. Omitted secret fields
// keep the stored value.
//
// The console dialog always sends app_id on edit; an unchanged value is
// ignored, while a new value must be paired with a new app_secret because
// credentials belong to one Lark app.
type updateAppRequest struct {
	Name              *string `json:"name"`
	AppID             *string `json:"app_id"`
	Mode              *string `json:"mode"`
	Brand             *string `json:"brand"`
	AppSecret         *string `json:"app_secret"`
	VerificationToken *string `json:"verification_token"`
	EncryptKey        *string `json:"encrypt_key"`
	UseForLogin       *bool   `json:"use_for_login"`
	DefaultAgentID    *string `json:"default_agent_id"`
	Enabled           *bool   `json:"enabled"`
}

// testMessageRequest is the POST /api/lark/apps/{id}/test-message body.
type testMessageRequest struct {
	ChatID string `json:"chat_id"`
}

func normalizeMode(mode string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", domain.LarkAppModeWS:
		return domain.LarkAppModeWS, true
	case domain.LarkAppModeWebhook:
		return domain.LarkAppModeWebhook, true
	default:
		return "", false
	}
}

func normalizeBrand(brand string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(brand)) {
	case "", "feishu":
		return "feishu", true
	case "lark":
		return "lark", true
	default:
		return "", false
	}
}
