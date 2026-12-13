package kagent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// maxMetaBytes bounds one source_meta snapshot. The panel needs at most a few
// kilobytes; anything larger would only bloat the agents table.
const maxMetaBytes = 32 << 10

// maxMetaString bounds every free-text field copied from a CR.
const maxMetaString = 500

type objectMeta struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	CreatedAt time.Time         `json:"creationTimestamp"`
	Labels    map[string]string `json:"labels"`
}

type conditionCR struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type artifactSource struct {
	OCI string `json:"oci"`
	Git *struct {
		URL    string `json:"url"`
		Commit string `json:"commit"`
	} `json:"git"`
	Bucket *struct {
		S3 struct {
			Endpoint string `json:"endpoint"`
			Bucket   string `json:"bucket"`
			Key      string `json:"key"`
		} `json:"s3"`
	} `json:"bucket"`
	Path string `json:"path"`
}

type templateSpec struct {
	Description string `json:"description"`
	ModelConfig *struct {
		Name string `json:"name"`
	} `json:"modelConfig"`
	Skills []struct {
		Name   string         `json:"name"`
		Source artifactSource `json:"source"`
	} `json:"skills"`
	Tools []toolBinding `json:"tools"`
}

type toolBinding struct {
	MCP *struct {
		Server struct {
			Kind      string `json:"kind"`
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"server"`
		Tools           []string `json:"tools"`
		RequireApproval bool     `json:"requireApproval"`
	} `json:"mcp"`
	SubAgent *struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		TemplateRef *struct {
			Name string `json:"name"`
		} `json:"templateRef"`
	} `json:"subAgent"`
}

type agentCR struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Template struct {
			Ref *struct {
				Name string `json:"name"`
			} `json:"ref"`
			Inline *templateSpec `json:"inline"`
		} `json:"template"`
		HarnessRef struct {
			Name string `json:"name"`
		} `json:"harnessRef"`
	} `json:"spec"`
	Status struct {
		Conditions               []conditionCR `json:"conditions"`
		DesiredRevision          string        `json:"desiredRevision"`
		LatestSuccessfulRevision string        `json:"latestSuccessfulRevision"`
		WorkloadImage            string        `json:"workloadImage"`
		Warnings                 []string      `json:"warnings"`
	} `json:"status"`
}

type templateCR struct {
	Metadata objectMeta   `json:"metadata"`
	Spec     templateSpec `json:"spec"`
}

type modelConfigCR struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	} `json:"spec"`
}

type mcpServerCR struct {
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		URL         string `json:"url"`
		Protocol    string `json:"protocol"`
		Description string `json:"description"`
	} `json:"spec"`
	Status struct {
		Conditions      []conditionCR `json:"conditions"`
		DiscoveredTools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"discoveredTools"`
	} `json:"status"`
}

// resources is the indexed kagent catalog used to enrich one agent.
type resources struct {
	templates    map[string]templateCR
	modelConfigs map[string]modelConfigCR
	mcpServers   map[string]mcpServerCR
}

// buildMeta converts one Agent CR plus the catalog into the whitelisted
// snapshot stored on the hub row. System prompts, environment variables,
// headers and secret references are never copied.
func buildMeta(agent agentCR, catalog resources) domain.KagentMeta {
	meta := domain.KagentMeta{
		Version:   1,
		Namespace: agent.Metadata.Namespace,
		Name:      agent.Metadata.Name,
		Harness:   truncate(agent.Spec.HarnessRef.Name, maxMetaString),
		Ready:     conditionTrue(agent.Status.Conditions, "Ready"),
	}
	var template templateSpec
	switch {
	case agent.Spec.Template.Ref != nil:
		meta.Template = truncate(agent.Spec.Template.Ref.Name, maxMetaString)
		if found, ok := catalog.templates[agent.Spec.Template.Ref.Name]; ok {
			template = found.Spec
		}
	case agent.Spec.Template.Inline != nil:
		meta.InlineTemplate = true
		template = *agent.Spec.Template.Inline
	}
	meta.Description = truncate(template.Description, 1000)

	for _, c := range agent.Status.Conditions {
		meta.Conditions = append(meta.Conditions, domain.KagentCondition{
			Type:    truncate(c.Type, maxMetaString),
			Status:  truncate(c.Status, maxMetaString),
			Reason:  truncate(c.Reason, maxMetaString),
			Message: truncate(c.Message, 300),
		})
	}
	if template.ModelConfig != nil {
		model := &domain.KagentModel{Config: truncate(template.ModelConfig.Name, maxMetaString)}
		if cfg, ok := catalog.modelConfigs[template.ModelConfig.Name]; ok {
			model.Provider = truncate(cfg.Spec.Provider, maxMetaString)
			model.Model = truncate(cfg.Spec.Model, maxMetaString)
		}
		meta.Model = model
	}
	for _, skill := range template.Skills {
		meta.Skills = append(meta.Skills, domain.KagentSkill{
			Name:   truncate(skill.Name, maxMetaString),
			Source: truncate(artifactLabel(skill.Source), maxMetaString),
		})
	}
	meta.Tools = buildTools(template.Tools, agent.Metadata.Namespace, catalog.mcpServers)
	for _, binding := range template.Tools {
		if binding.SubAgent == nil {
			continue
		}
		sub := domain.KagentSubAgent{
			Name:        truncate(binding.SubAgent.Name, maxMetaString),
			Description: truncate(binding.SubAgent.Description, maxMetaString),
		}
		if binding.SubAgent.TemplateRef != nil {
			sub.Template = truncate(binding.SubAgent.TemplateRef.Name, maxMetaString)
		}
		meta.SubAgents = append(meta.SubAgents, sub)
	}
	meta.DesiredRevision = truncate(agent.Status.DesiredRevision, maxMetaString)
	meta.LatestSuccessfulRevision = truncate(agent.Status.LatestSuccessfulRevision, maxMetaString)
	meta.WorkloadImage = truncate(agent.Status.WorkloadImage, maxMetaString)
	for _, warning := range agent.Status.Warnings {
		meta.Warnings = append(meta.Warnings, truncate(warning, maxMetaString))
	}
	return compactMeta(meta)
}

// buildTools groups template tool bindings by RemoteMCPServer and resolves the
// server URL/protocol and discovered tool count.
func buildTools(bindings []toolBinding, agentNamespace string, servers map[string]mcpServerCR) []domain.KagentToolServer {
	byName := map[string]int{}
	out := make([]domain.KagentToolServer, 0, len(bindings))
	for _, binding := range bindings {
		if binding.MCP == nil {
			continue
		}
		name := binding.MCP.Server.Name
		if name == "" {
			continue
		}
		index, seen := byName[name]
		if !seen {
			server := domain.KagentToolServer{
				Server:          truncate(name, maxMetaString),
				Namespace:       truncate(binding.MCP.Server.Namespace, maxMetaString),
				RequireApproval: binding.MCP.RequireApproval,
			}
			if found, ok := servers[name]; ok {
				server.URL = truncate(found.Spec.URL, maxMetaString)
				server.Protocol = truncate(found.Spec.Protocol, maxMetaString)
				server.Accepted = conditionTrue(found.Status.Conditions, "Accepted")
				server.DiscoveredCount = len(found.Status.DiscoveredTools)
			}
			out = append(out, server)
			byName[name] = len(out) - 1
			index = len(out) - 1
		} else if binding.MCP.RequireApproval {
			out[index].RequireApproval = true
		}
		for _, tool := range binding.MCP.Tools {
			if len(out[index].Tools) >= 50 {
				break
			}
			out[index].Tools = append(out[index].Tools, truncate(tool, maxMetaString))
		}
	}
	return out
}

// compactMeta keeps the snapshot under maxMetaBytes by dropping the bulky
// display fields first. It never drops the identity/readiness fields.
func compactMeta(meta domain.KagentMeta) domain.KagentMeta {
	raw, err := json.Marshal(meta)
	if err != nil || len(raw) <= maxMetaBytes {
		return meta
	}
	for i := range meta.Conditions {
		meta.Conditions[i].Message = ""
	}
	meta.Warnings = nil
	raw, err = json.Marshal(meta)
	if err != nil || len(raw) <= maxMetaBytes {
		return meta
	}
	for i := range meta.Tools {
		meta.Tools[i].Tools = nil
	}
	raw, err = json.Marshal(meta)
	if err != nil || len(raw) <= maxMetaBytes {
		return meta
	}
	return domain.KagentMeta{
		Version:   meta.Version,
		Namespace: meta.Namespace,
		Name:      meta.Name,
		Template:  meta.Template,
		Harness:   meta.Harness,
		Ready:     meta.Ready,
		Model:     meta.Model,
	}
}

func conditionTrue(conditions []conditionCR, want string) bool {
	for _, c := range conditions {
		if strings.EqualFold(c.Type, want) {
			return strings.EqualFold(c.Status, "True")
		}
	}
	return false
}

func artifactLabel(source artifactSource) string {
	switch {
	case strings.TrimSpace(source.OCI) != "":
		return "oci:" + source.OCI
	case source.Git != nil:
		return "git:" + source.Git.URL + "@" + source.Git.Commit
	case source.Bucket != nil:
		s3 := source.Bucket.S3
		return "s3:" + s3.Endpoint + "/" + s3.Bucket + "/" + s3.Key
	case strings.TrimSpace(source.Path) != "":
		return "path:" + source.Path
	}
	return ""
}

func truncate(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// parseList decodes a kagent list response into typed objects.
func parseList[T any](items []json.RawMessage, kind string) ([]T, []string) {
	out := make([]T, 0, len(items))
	var warnings []string
	for _, raw := range items {
		var obj T
		if err := json.Unmarshal(raw, &obj); err != nil {
			warnings = append(warnings, fmt.Sprintf("解析 %s 失败: %v", kind, err))
			continue
		}
		out = append(out, obj)
	}
	return out, warnings
}
