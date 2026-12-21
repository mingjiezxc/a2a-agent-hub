// Package audit defines the append-only audit contract.
package audit

import "context"

const (
	ActionLoginStart            = "auth.login.start"
	ActionLoginSuccess          = "auth.login.success"
	ActionLoginFailure          = "auth.login.failure"
	ActionLogout                = "auth.logout"
	ActionAdminBootstrap        = "auth.admin.bootstrap"
	ActionCredentialCreate      = "credential.create"
	ActionCredentialRevoke      = "credential.revoke"
	ActionVirtualTokenCreate    = "virtual_token.create"
	ActionVirtualTokenUpdate    = "virtual_token.update"
	ActionVirtualTokenRevoke    = "virtual_token.revoke"
	ActionAgentCreate           = "agent.create"
	ActionAgentUpdate           = "agent.update"
	ActionAgentDelete           = "agent.delete"
	ActionAgentRefresh          = "agent.refresh"
	ActionAgentAccessUpdate     = "agent.access.update"
	ActionAgentA2ACLIUpdate     = "agent.a2a_cli.update"
	ActionAgentSourceCreate     = "agent_source.create"
	ActionAgentSourceUpdate     = "agent_source.update"
	ActionAgentSourceDelete     = "agent_source.delete"
	ActionAgentSourceSync       = "agent_source.sync"
	ActionKubeClusterCreate     = "kube.cluster.create"
	ActionKubeClusterUpdate     = "kube.cluster.update"
	ActionKubeClusterDelete     = "kube.cluster.delete"
	ActionKubeClusterTest       = "kube.cluster.test"
	ActionKubeAssociationCreate = "kube.association.create"
	ActionKubeAssociationUpdate = "kube.association.update"
	ActionKubeAssociationDelete = "kube.association.delete"
	ActionKubeAssociationSync   = "kube.association.sync"
	ActionKubeResourcePreview   = "kube.resource.preview"
	ActionKubeResourceApply     = "kube.resource.apply"
	ActionKubeResourceAdopt     = "kube.resource.adopt"
	ActionKubeResourceDelete    = "kube.resource.delete"
	ActionKubeConfigMapCreate   = "kube.configmap.create"
	ActionKubeConfigMapUpdate   = "kube.configmap.update"
	ActionKubeConfigMapDelete   = "kube.configmap.delete"
	ActionKubeSecretCreate      = "kube.secret.create"
	ActionKubeSecretUpdate      = "kube.secret.update"
	ActionKubeSecretDelete      = "kube.secret.delete"
	ActionKubeMCPDeploy         = "kube.mcp.deploy"
	ActionKubeMCPUpdate         = "kube.mcp.update"
	ActionKubeMCPDelete         = "kube.mcp.delete"
	ActionGroupCreate           = "group.create"
	ActionGroupUpdate           = "group.update"
	ActionGroupDelete           = "group.delete"
	ActionUserRoleUpdate        = "user.role.update"
	ActionUserStatusUpdate      = "user.status.update"
	ActionLarkAppCreate         = "lark_app.create"
	ActionLarkAppUpdate         = "lark_app.update"
	ActionLarkAppDelete         = "lark_app.delete"
	ActionLarkAppEnable         = "lark_app.enable"
	ActionLarkAppDisable        = "lark_app.disable"
	ActionLarkAppTest           = "lark_app.test"
	ActionMCPAuthSuccess        = "mcp.authenticate.success"
	ActionMCPAuthFailure        = "mcp.authenticate.failure"
	ActionMCPToolCall           = "mcp.tool.call"
	ActionLarkBotMessage        = "lark.bot.message"
	ActionLarkCardError         = "lark.card.error"
	ActionLarkAttachmentSave    = "lark.attachment.save"
)

// Event is one audit entry. DetailJSON must already be redacted.
type Event struct {
	ActorUserID string
	ActorType   string // user | token | system | anonymous
	Action      string
	TargetType  string
	TargetID    string
	Outcome     string // success | failure
	Reason      string
	IP          string
	UserAgent   string
	DetailJSON  string
	TraceID     string
}

type Recorder interface {
	Record(ctx context.Context, e Event) error
}

type Noop struct{}

func (Noop) Record(context.Context, Event) error { return nil }
