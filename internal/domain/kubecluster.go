package domain

import "time"

// Kube cluster authentication methods and health states.
const (
	KubeClusterAuthInCluster  = "in_cluster"
	KubeClusterAuthKubeconfig = "kubeconfig"
	KubeClusterAuthAPIToken   = "api_token"

	KubeClusterBuiltInID = "incluster"

	KubeTestStatusUnknown = "unknown"
	KubeTestStatusOK      = "ok"
	KubeTestStatusError   = "error"
)

// KubeCluster is one Kubernetes API connection known to Kube Admin. Credentials
// are never part of this value: they live encrypted in a separate table.
type KubeCluster struct {
	ID                  string
	Name                string
	AuthType            string
	APIServer           string
	KubeconfigContext   string
	DiscoveryNamespaces []string
	WriteNamespaces     []string
	// NamespacesInitialized is an internal bootstrap marker used once to copy
	// the legacy KUBE_*_NAMESPACES environment values into the built-in row.
	NamespacesInitialized bool
	LastTestStatus        string
	LastTestDetail        string
	LastTestedAt          *time.Time
	CreatedBy             string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	CredentialConfigured  bool
	AssociationCount      int
}

// BuiltIn reports whether this is the Hub's own in-cluster connection.
func (c KubeCluster) BuiltIn() bool {
	return c.ID == KubeClusterBuiltInID || c.AuthType == KubeClusterAuthInCluster
}
