package agents

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// AgentDTO is the public agents API object documented in docs/api-contract.md.
// It never carries the auth secret.
type AgentDTO struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	URL             string          `json:"url"`
	CardURL         string          `json:"card_url"`
	ProtocolVersion string          `json:"protocol_version"`
	Transport       string          `json:"transport"`
	Status          string          `json:"status"`
	StatusDetail    string          `json:"status_detail"`
	AccessMode      string          `json:"access_mode"`
	A2ACLIEnabled   bool            `json:"a2a_cli_enabled"`
	AuthType        string          `json:"auth_type"`
	AuthHeaderName  string          `json:"auth_header_name"`
	HasAuth         bool            `json:"has_auth"`
	Skills          []SkillDTO      `json:"skills"`
	Capabilities    CapabilitiesDTO `json:"capabilities"`
	Interfaces      []InterfaceDTO  `json:"interfaces"`
	MCPServerCount  int             `json:"mcp_server_count"`
	// Source is set only for agents discovered from an agent source (kagent).
	Source *AgentSourceBrief `json:"source,omitempty"`
	// Kagent carries the kagent-side snapshot; only the admin detail view gets it.
	Kagent        *domain.KagentMeta `json:"kagent,omitempty"`
	CreatedAt     time.Time          `json:"created_at"`
	UpdatedAt     time.Time          `json:"updated_at"`
	LastCheckedAt *time.Time         `json:"last_checked_at"`
	Card          map[string]any     `json:"card,omitempty"`
}

// AgentSourceBrief is the compact source projection rendered as a badge/link.
type AgentSourceBrief struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	ClusterID string `json:"cluster_id"`
	Ref       string `json:"ref"`
	State     string `json:"state"`
	Ready     bool   `json:"ready"`
}

// SkillDTO mirrors a2a.AgentSkill for the API.
type SkillDTO struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// CapabilitiesDTO mirrors a2a.AgentCapabilities for the API.
type CapabilitiesDTO struct {
	Streaming         bool `json:"streaming"`
	PushNotifications bool `json:"pushNotifications"`
	ExtendedAgentCard bool `json:"extendedAgentCard"`
}

// InterfaceDTO mirrors a2a.AgentInterface for the API.
type InterfaceDTO struct {
	URL             string `json:"url"`
	Transport       string `json:"transport"`
	ProtocolVersion string `json:"protocolVersion"`
}

// CardMeta is the card-derived part of an agent DTO.
type CardMeta struct {
	Skills       []SkillDTO
	Capabilities CapabilitiesDTO
	Interfaces   []InterfaceDTO
}

// EmptyCardMeta returns zero values with non-nil slices so JSON stays stable.
func EmptyCardMeta() CardMeta {
	return CardMeta{Skills: []SkillDTO{}, Interfaces: []InterfaceDTO{}}
}

// ParseCardMeta derives the DTO fields from stored card JSON.
func ParseCardMeta(cardJSON string) CardMeta {
	meta := EmptyCardMeta()
	cardJSON = strings.TrimSpace(cardJSON)
	if cardJSON == "" {
		return meta
	}
	// ParseCard normalizes v0.3 cards into the v1.0 shape, so legacy agents
	// still expose their interfaces and capabilities.
	card, err := a2a.ParseCard([]byte(cardJSON))
	if err != nil || card == nil {
		return meta
	}
	meta.Capabilities = CapabilitiesDTO{
		Streaming:         card.Capabilities.Streaming,
		PushNotifications: card.Capabilities.PushNotifications,
		ExtendedAgentCard: card.Capabilities.ExtendedAgentCard,
	}
	for _, skill := range card.Skills {
		tags := skill.Tags
		if tags == nil {
			tags = []string{}
		}
		meta.Skills = append(meta.Skills, SkillDTO{
			ID:          skill.ID,
			Name:        skill.Name,
			Description: skill.Description,
			Tags:        tags,
		})
	}
	for _, iface := range card.SupportedInterfaces {
		if iface == nil {
			continue
		}
		meta.Interfaces = append(meta.Interfaces, InterfaceDTO{
			URL:             iface.URL,
			Transport:       string(iface.ProtocolBinding),
			ProtocolVersion: string(iface.ProtocolVersion),
		})
	}
	return meta
}

// RawCard decodes stored card JSON into a generic object for the detail view.
func RawCard(cardJSON string) map[string]any {
	cardJSON = strings.TrimSpace(cardJSON)
	if cardJSON == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(cardJSON), &out); err != nil {
		return nil
	}
	return out
}

// ParseKagentMeta decodes the stored kagent snapshot. A malformed or empty
// snapshot yields nil so a stale row never breaks the agent API.
func ParseKagentMeta(raw string) *domain.KagentMeta {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var meta domain.KagentMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return nil
	}
	if meta.Name == "" {
		return nil
	}
	return &meta
}
