package kubeadmin

import (
	"net/http"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubecluster"
)

// ClusterDTO is the public cluster connection shape. It never carries tokens,
// certificates, private keys, raw kubeconfig or CA material.
type ClusterDTO struct {
	ID                   string     `json:"id"`
	Name                 string     `json:"name"`
	AuthType             string     `json:"auth_type"`
	APIServer            string     `json:"api_server"`
	BuiltIn              bool       `json:"built_in"`
	DiscoveryNamespaces  []string   `json:"discovery_namespaces"`
	WriteNamespaces      []string   `json:"write_namespaces"`
	CredentialConfigured bool       `json:"credential_configured"`
	LastTestStatus       string     `json:"last_test_status"`
	LastTestDetail       string     `json:"last_test_detail"`
	LastTestedAt         *time.Time `json:"last_tested_at"`
	AssociationCount     int        `json:"association_count"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func clusterToDTO(c domain.KubeCluster) ClusterDTO {
	return ClusterDTO{
		ID:                   c.ID,
		Name:                 c.Name,
		AuthType:             c.AuthType,
		APIServer:            c.APIServer,
		BuiltIn:              c.BuiltIn(),
		DiscoveryNamespaces:  append([]string{}, c.DiscoveryNamespaces...),
		WriteNamespaces:      append([]string{}, c.WriteNamespaces...),
		CredentialConfigured: c.CredentialConfigured || c.BuiltIn(),
		LastTestStatus:       c.LastTestStatus,
		LastTestDetail:       c.LastTestDetail,
		LastTestedAt:         c.LastTestedAt,
		AssociationCount:     c.AssociationCount,
		CreatedAt:            c.CreatedAt,
		UpdatedAt:            c.UpdatedAt,
	}
}

func (s *Service) handleClusterList(w http.ResponseWriter, r *http.Request) {
	list, err := s.clusters.List(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]ClusterDTO, 0, len(list))
	for _, c := range list {
		out = append(out, clusterToDTO(c))
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleClusterGet(w http.ResponseWriter, r *http.Request) {
	c, err := s.clusters.Get(r.Context(), r.PathValue("clusterId"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, clusterToDTO(c), "ok")
}

func (s *Service) handleClusterCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in struct {
		AuthType string `json:"auth_type"`
		kubecluster.CreateTokenInput
	}
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if in.AuthType != "" && in.AuthType != domain.KubeClusterAuthAPIToken {
		httpx.WriteError(w, r, apperr.Invalid("该接口只接受 api_token；kubeconfig 请使用导入接口"))
		return
	}
	c, err := s.clusters.CreateWithToken(r.Context(), actor.User.ID, in.CreateTokenInput)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.record(r.Context(), actor, audit.ActionKubeClusterCreate, "kube_cluster", c.ID, domain.AuditOutcomeSuccess, "",
		map[string]any{"name": c.Name, "auth_type": c.AuthType})
	s.created(w, r, clusterToDTO(c))
}

func (s *Service) handleClusterUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in kubecluster.UpdateInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	id := r.PathValue("clusterId")
	c, err := s.clusters.Update(r.Context(), id, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	rotated := in.Token != nil || in.CAPEM != nil || in.Kubeconfig != nil || in.Context != nil
	s.record(r.Context(), actor, audit.ActionKubeClusterUpdate, "kube_cluster", c.ID, domain.AuditOutcomeSuccess, "",
		map[string]any{"name": c.Name, "credentials_rotated": rotated})
	s.ok(w, r, clusterToDTO(c), "已保存")
}

func (s *Service) handleClusterDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	id := r.PathValue("clusterId")
	c, err := s.clusters.Get(r.Context(), id)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.clusters.Delete(r.Context(), id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.record(r.Context(), actor, audit.ActionKubeClusterDelete, "kube_cluster", id, domain.AuditOutcomeSuccess, "",
		map[string]any{"name": c.Name, "auth_type": c.AuthType})
	s.ok(w, r, nil, "已删除集群连接")
}

func (s *Service) handleClusterTestSaved(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	id := r.PathValue("clusterId")
	result, err := s.clusters.TestSaved(r.Context(), id)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	outcome := domain.AuditOutcomeSuccess
	reason := ""
	if result.Status != domain.KubeTestStatusOK {
		outcome = domain.AuditOutcomeFailure
		reason = result.Detail
	}
	s.record(r.Context(), actor, audit.ActionKubeClusterTest, "kube_cluster", id, outcome, reason,
		map[string]any{"status": result.Status})
	s.ok(w, r, result, "测试完成")
}

func (s *Service) handleClusterTestCandidate(w http.ResponseWriter, r *http.Request) {
	var in kubecluster.CandidateInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	result, err := s.clusters.TestCandidate(r.Context(), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, result, "测试完成")
}

func (s *Service) handleKubeconfigPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kubeconfig string `json:"kubeconfig"`
	}
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	contexts, err := s.clusters.KubeconfigContexts(in.Kubeconfig)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, map[string]any{"contexts": contexts}, "ok")
}

func (s *Service) handleClusterImportKubeconfig(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in kubecluster.ImportKubeconfigInput
	if err := httpx.DecodeJSON(w, r, &in, 4<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	created, err := s.clusters.ImportKubeconfig(r.Context(), actor.User.ID, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]ClusterDTO, 0, len(created))
	for _, c := range created {
		out = append(out, clusterToDTO(c))
		s.record(r.Context(), actor, audit.ActionKubeClusterCreate, "kube_cluster", c.ID, domain.AuditOutcomeSuccess, "",
			map[string]any{"name": c.Name, "auth_type": c.AuthType})
	}
	s.created(w, r, out)
}
