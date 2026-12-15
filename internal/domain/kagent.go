package domain

import "time"

// AgentSource kinds and states. A source is a deployment the console mirrors
// (currently only kagent); an agent either belongs to it ("active") or was
// removed upstream while the hub row is kept for its history ("missing").
const (
	AgentSourceKindKagent = "kagent"

	AgentSourceStatusOK      = "ok"
	AgentSourceStatusError   = "error"
	AgentSourceStatusUnknown = "unknown"

	AgentSourceStateActive  = "active"
	AgentSourceStateMissing = "missing"
)

// AgentSource is a discovered agent directory (kagent namespace) the hub
// mirrors. It carries no credentials: the in-cluster ServiceAccount token is
// projected by Kubernetes and never stored.
type AgentSource struct {
	ID   string
	Name string
	Kind string
	// ClusterID identifies the Kube Admin connection this source is read from.
	ClusterID     string
	Namespace     string
	ControllerURL string
	// ConsoleURL is an optional browser-facing Kagent UI URL set by an admin.
	ConsoleURL   string
	SyncInterval int
	// DefaultAccessMode is applied to agents created by this source. An
	// existing agent keeps its own access_mode/entries (manual ACL wins).
	DefaultAccessMode string
	Enabled           bool
	Status            string
	StatusDetail      string
	LastSyncedAt      *time.Time
	CreatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	AgentCount        int
	MissingCount      int
}

// AgentgatewaySource is an associated agentgateway installation, anchored to
// one Gateway resource. No cluster credentials are stored.
type AgentgatewaySource struct {
	ID           string
	Name         string
	ClusterID    string
	Namespace    string
	GatewayName  string
	GatewayClass string
	Enabled      bool
	Status       string
	StatusDetail string
	LastSyncedAt *time.Time
	CreatedBy    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// KagentMeta is the whitelisted kagent-side snapshot stored on a linked agent.
// It deliberately excludes system prompts, environment variables, headers and
// secret references: those never leave the source cluster.
type KagentMeta struct {
	Version                  int                `json:"v"`
	Namespace                string             `json:"namespace"`
	Name                     string             `json:"name"`
	Template                 string             `json:"template"`
	InlineTemplate           bool               `json:"inline_template"`
	Harness                  string             `json:"harness"`
	Description              string             `json:"description,omitempty"`
	Ready                    bool               `json:"ready"`
	Conditions               []KagentCondition  `json:"conditions,omitempty"`
	Model                    *KagentModel       `json:"model,omitempty"`
	Skills                   []KagentSkill      `json:"skills,omitempty"`
	Tools                    []KagentToolServer `json:"tools,omitempty"`
	SubAgents                []KagentSubAgent   `json:"sub_agents,omitempty"`
	DesiredRevision          string             `json:"desired_revision,omitempty"`
	LatestSuccessfulRevision string             `json:"latest_successful_revision,omitempty"`
	WorkloadImage            string             `json:"workload_image,omitempty"`
	Warnings                 []string           `json:"warnings,omitempty"`
}

// KagentCondition mirrors one status condition.
type KagentCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// KagentModel is the resolved ModelConfig of the agent template.
type KagentModel struct {
	Config   string `json:"config"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// KagentSkill is one OCI/git artifact declared by the template.
type KagentSkill struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// KagentToolServer groups the template's tool selection by RemoteMCPServer.
type KagentToolServer struct {
	Server          string   `json:"server"`
	Namespace       string   `json:"namespace,omitempty"`
	URL             string   `json:"url,omitempty"`
	Protocol        string   `json:"protocol,omitempty"`
	Accepted        bool     `json:"accepted"`
	DiscoveredCount int      `json:"discovered_count"`
	Tools           []string `json:"tools,omitempty"`
	RequireApproval bool     `json:"require_approval"`
}

// KagentSubAgent is one subAgent tool binding of the template.
type KagentSubAgent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Template    string `json:"template"`
}
