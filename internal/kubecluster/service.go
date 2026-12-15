// Package kubecluster owns the admin-managed Kubernetes connections used by
// Kube Admin. Credentials are encrypted at rest and never leave this package in
// public DTOs; callers receive an authenticated client scoped to one cluster.
package kubecluster

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubeconfig"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

const defaultTimeout = 20 * time.Second

// Deps are the connection registry collaborators.
type Deps struct {
	DB     *sql.DB
	Box    *secrets.Box
	Config *config.Config
	Logger *slog.Logger
}

// Service stores connections, resolves Kubernetes clients and runs connection
// tests.
type Service struct {
	db      *sql.DB
	box     *secrets.Box
	cfg     *config.Config
	log     *slog.Logger
	now     func() time.Time
	timeout time.Duration

	mu    sync.Mutex
	cache map[string]cachedClient
}

type cachedClient struct {
	fingerprint string
	client      *kube.Client
}

// NewService builds the cluster registry.
func NewService(d Deps) *Service {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		db:      d.DB,
		box:     d.Box,
		cfg:     d.Config,
		log:     log,
		now:     time.Now,
		timeout: defaultTimeout,
		cache:   map[string]cachedClient{},
	}
}

// TestResult is the public result of a connection test.
type TestResult struct {
	Status   string     `json:"status"`
	Detail   string     `json:"detail"`
	TestedAt *time.Time `json:"tested_at"`
}

// CandidateInput describes an unsaved connection for testing.
type CandidateInput struct {
	// ClusterID is optional for testing a new credential against an existing
	// API-token connection. Omitted CA material is then taken from that
	// connection so a token-only rotation can be tested without re-entering the
	// CA. The candidate itself is still never persisted by this call.
	ClusterID  string `json:"cluster_id,omitempty"`
	AuthType   string `json:"auth_type"`
	APIServer  string `json:"api_server"`
	Token      string `json:"token"`
	CAPEM      string `json:"ca_pem"`
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
}

// CreateTokenInput is the API-token cluster creation payload.
type CreateTokenInput struct {
	Name                string   `json:"name"`
	APIServer           string   `json:"api_server"`
	Token               string   `json:"token"`
	CAPEM               string   `json:"ca_pem"`
	DiscoveryNamespaces []string `json:"discovery_namespaces"`
	WriteNamespaces     []string `json:"write_namespaces"`
}

// KubeconfigImportItem is one selected context in a kubeconfig import.
type KubeconfigImportItem struct {
	Context string `json:"context"`
	Name    string `json:"name"`
}

// ImportKubeconfigInput is the bulk kubeconfig import payload.
type ImportKubeconfigInput struct {
	Kubeconfig          string                 `json:"kubeconfig"`
	Contexts            []KubeconfigImportItem `json:"contexts"`
	DiscoveryNamespaces []string               `json:"discovery_namespaces"`
	WriteNamespaces     []string               `json:"write_namespaces"`
}

// UpdateInput patches mutable cluster settings and optionally rotates
// credentials. Pointer fields preserve omitted values.
type UpdateInput struct {
	Name                *string   `json:"name"`
	DiscoveryNamespaces *[]string `json:"discovery_namespaces"`
	WriteNamespaces     *[]string `json:"write_namespaces"`
	Token               *string   `json:"token"`
	CAPEM               *string   `json:"ca_pem"`
	Kubeconfig          *string   `json:"kubeconfig"`
	Context             *string   `json:"context"`
}

// EnsureBuiltin makes sure the fixed in-cluster row exists and copies the
// legacy KUBE_*_NAMESPACES environment values into it exactly once.
func (s *Service) EnsureBuiltin(ctx context.Context) error {
	if err := db.EnsureBuiltinKubeCluster(ctx, s.db); err != nil {
		return err
	}
	discovery := filterNamespaces(s.cfgNamespaces(true))
	write := filterNamespaces(s.cfgNamespaces(false))
	_, err := db.SeedBuiltinKubeNamespaces(ctx, s.db, discovery, write, s.now())
	if err != nil {
		return err
	}
	return nil
}

func (s *Service) cfgNamespaces(discovery bool) []string {
	if s.cfg == nil {
		return nil
	}
	if discovery {
		return s.cfg.KubeDiscoveryNamespaces
	}
	return s.cfg.KubeWriteNamespaces
}

func filterNamespaces(in []string) []string {
	out, err := NormalizeNamespaces(in)
	if err != nil {
		// Legacy env values are best-effort; bad entries are dropped with a
		// warning instead of blocking startup.
		out = make([]string, 0, len(in))
		seen := map[string]bool{}
		for _, raw := range in {
			ns := strings.TrimSpace(raw)
			if ns == "" || len(ns) > 63 || !namespacePattern.MatchString(ns) || seen[ns] {
				continue
			}
			seen[ns] = true
			out = append(out, ns)
		}
	}
	return out
}

// List returns every configured connection.
func (s *Service) List(ctx context.Context) ([]domain.KubeCluster, error) {
	list, err := db.ListKubeClusters(ctx, s.db)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return list, nil
}

// Get returns one connection by id.
func (s *Service) Get(ctx context.Context, id string) (domain.KubeCluster, error) {
	c, err := db.GetKubeCluster(ctx, s.db, strings.TrimSpace(id))
	if errors.Is(err, db.ErrKubeClusterNotFound) {
		return domain.KubeCluster{}, apperr.NotFound("集群连接不存在")
	}
	if err != nil {
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	return c, nil
}

// Client returns an authenticated Kubernetes client for one connection. It is
// the single client source used by Kube Admin and kagent sync.
func (s *Service) Client(ctx context.Context, id string) (*kube.Client, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	fingerprint := "incluster"
	if c.AuthType != domain.KubeClusterAuthInCluster {
		enc, err := db.GetKubeClusterCredential(ctx, s.db, c.ID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		if enc == "" {
			return nil, apperr.Invalid("该集群连接尚未保存凭据")
		}
		sum := sha256.Sum256([]byte(enc))
		fingerprint = fmt.Sprintf("%x", sum)
	}
	return s.clientFor(ctx, c, fingerprint)
}

func (s *Service) clientFor(ctx context.Context, c domain.KubeCluster, fingerprint string) (*kube.Client, error) {
	s.mu.Lock()
	if entry, ok := s.cache[c.ID]; ok && entry.fingerprint == fingerprint {
		client := entry.client
		s.mu.Unlock()
		return client, nil
	}
	s.mu.Unlock()

	client, err := s.buildClient(ctx, c)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if old, ok := s.cache[c.ID]; ok && old.client != nil && old.fingerprint != fingerprint {
		old.client.CloseIdleConnections()
	}
	s.cache[c.ID] = cachedClient{fingerprint: fingerprint, client: client}
	s.mu.Unlock()
	return client, nil
}

func (s *Service) buildClient(ctx context.Context, c domain.KubeCluster) (*kube.Client, error) {
	if c.AuthType == domain.KubeClusterAuthInCluster {
		if !kube.InClusterAvailable() {
			return nil, apperr.Invalid("当前实例不在 Kubernetes 集群内（未检测到 ServiceAccount），内置集群不可用")
		}
		client, err := kube.NewInCluster(s.timeout)
		if err != nil {
			return nil, apperr.Invalid(err.Error())
		}
		return client, nil
	}
	cred, err := s.loadCredential(ctx, c)
	if err != nil {
		return nil, err
	}
	return s.clientForCredential(c.APIServer, cred)
}

func (s *Service) loadCredential(ctx context.Context, c domain.KubeCluster) (credentialEnvelope, error) {
	enc, err := db.GetKubeClusterCredential(ctx, s.db, c.ID)
	if err != nil {
		return credentialEnvelope{}, apperr.Internal(err)
	}
	if enc == "" {
		return credentialEnvelope{}, apperr.Invalid("该集群连接尚未保存凭据")
	}
	if s.box == nil {
		return credentialEnvelope{}, apperr.Internal(errors.New("credential box unavailable"))
	}
	var cred credentialEnvelope
	if err := s.box.DecryptJSON(enc, &cred); err != nil {
		return credentialEnvelope{}, apperr.Invalid("集群凭据无法解密，请重新录入凭据")
	}
	if err := validateCredentialEnvelope(cred); err != nil {
		return credentialEnvelope{}, apperr.Invalid("集群凭据无效，请重新录入")
	}
	return cred, nil
}

func (s *Service) encryptCredential(cred credentialEnvelope) (string, error) {
	if s.box == nil {
		return "", apperr.Internal(errors.New("credential box unavailable"))
	}
	enc, err := s.box.EncryptJSON(cred)
	if err != nil {
		return "", apperr.Internal(err)
	}
	return enc, nil
}

func (s *Service) invalidate(id string) {
	s.mu.Lock()
	if entry, ok := s.cache[id]; ok && entry.client != nil {
		entry.client.CloseIdleConnections()
	}
	delete(s.cache, id)
	s.mu.Unlock()
}

func (s *Service) testClient(ctx context.Context, client *kube.Client) TestResult {
	now := s.now().UTC()
	res := TestResult{Status: domain.KubeTestStatusError, TestedAt: &now}
	allowed, err := client.Allowed(ctx, "get", kube.Namespaces, "", "")
	if err != nil {
		var apiErr *kube.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden {
			// The credential authenticated (otherwise Kubernetes returns 401),
			// but this hardened cluster does not let the identity create a
			// SelfSubjectAccessReview. Treat it as reachable with restricted
			// (unverified) RBAC instead of rejecting a valid connection.
			res.Status = domain.KubeTestStatusOK
			res.Detail = "连接成功：API Server 可达；当前凭据无权执行访问检查，按受限权限处理"
			return res
		}
		res.Detail = describeKubeError(err)
		return res
	}
	res.Status = domain.KubeTestStatusOK
	if allowed {
		res.Detail = "连接成功：API Server 可达，凭据有效"
	} else {
		res.Detail = "连接成功：API Server 可达；凭据受命名空间 RBAC 限制"
	}
	return res
}

func (s *Service) candidateCredential(in CandidateInput) (string, credentialEnvelope, error) {
	switch strings.TrimSpace(in.AuthType) {
	case domain.KubeClusterAuthAPIToken:
		apiServer, err := normalizeAPIServer(in.APIServer)
		if err != nil {
			return "", credentialEnvelope{}, err
		}
		token, err := normalizeToken(in.Token)
		if err != nil {
			return "", credentialEnvelope{}, err
		}
		ca, err := encodeCAPEM(in.CAPEM)
		if err != nil {
			return "", credentialEnvelope{}, err
		}
		cred := credentialEnvelope{Token: token, CAPEM: ca}
		if err := validateCredentialEnvelope(cred); err != nil {
			return "", credentialEnvelope{}, err
		}
		return apiServer, cred, nil
	case domain.KubeClusterAuthKubeconfig:
		if strings.TrimSpace(in.Kubeconfig) == "" {
			return "", credentialEnvelope{}, apperr.Invalid("请提供 kubeconfig YAML")
		}
		sel, err := kubeconfig.Select([]byte(in.Kubeconfig), strings.TrimSpace(in.Context))
		if err != nil {
			return "", credentialEnvelope{}, apperr.Invalid(err.Error())
		}
		apiServer, cred, err := credentialFromKubeconfigSelection(sel)
		if err != nil {
			return "", credentialEnvelope{}, err
		}
		return apiServer, cred, nil
	default:
		return "", credentialEnvelope{}, apperr.Invalid("认证方式必须是 kubeconfig 或 api_token")
	}
}

// TestCandidate tests unsaved credentials without recording them.
func (s *Service) TestCandidate(ctx context.Context, in CandidateInput) (TestResult, error) {
	apiServer, cred, err := s.candidateCredential(in)
	if err != nil {
		return TestResult{}, err
	}
	if in.ClusterID != "" && strings.TrimSpace(in.AuthType) == domain.KubeClusterAuthAPIToken && len(cred.CAPEM) == 0 {
		existing, err := s.Get(ctx, in.ClusterID)
		if err != nil {
			return TestResult{}, err
		}
		if existing.AuthType != domain.KubeClusterAuthAPIToken {
			return TestResult{}, apperr.Invalid("该集群不是 API Token 连接，不能复用其 CA")
		}
		if existing.APIServer != "" && apiServer != existing.APIServer {
			return TestResult{}, apperr.Invalid("候选连接与所选集群的 API Server 不一致")
		}
		stored, err := s.loadCredential(ctx, existing)
		if err == nil {
			cred.CAPEM = stored.CAPEM
			if err := validateCredentialEnvelope(cred); err != nil {
				return TestResult{}, err
			}
		}
	}
	client, err := s.clientForCredential(apiServer, cred)
	if err != nil {
		return TestResult{}, err
	}
	return s.testClient(ctx, client), nil
}

// TestSaved tests the stored credentials of an existing connection and records
// the outcome.
func (s *Service) TestSaved(ctx context.Context, id string) (TestResult, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	var res TestResult
	client, buildErr := s.buildClient(ctx, c)
	if buildErr != nil {
		now := s.now().UTC()
		res = TestResult{Status: domain.KubeTestStatusError, Detail: buildErr.Error(), TestedAt: &now}
	} else {
		res = s.testClient(ctx, client)
	}
	at := s.now().UTC()
	if res.TestedAt == nil {
		res.TestedAt = &at
	}
	if err := db.UpdateKubeClusterTestResult(ctx, s.db, c.ID, res.Status, res.Detail, at); err != nil {
		return TestResult{}, apperr.Internal(err)
	}
	return res, nil
}

// KubeconfigContexts returns non-secret metadata for every kubeconfig context.
func (s *Service) KubeconfigContexts(raw string) ([]kubeconfig.ContextInfo, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, apperr.Invalid("请提供 kubeconfig YAML")
	}
	contexts, err := kubeconfig.Inspect([]byte(raw))
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	return contexts, nil
}

func validateClusterName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", apperr.Invalid("集群名称不能为空")
	}
	if utf8.RuneCountInString(name) > 64 {
		return "", apperr.Invalid("集群名称不能超过 64 个字符")
	}
	if strings.ContainsAny(name, "\r\n\t") {
		return "", apperr.Invalid("集群名称不能包含控制字符")
	}
	return name, nil
}

// CreateWithToken creates an API-token connection after testing it.
func (s *Service) CreateWithToken(ctx context.Context, actorID string, in CreateTokenInput) (domain.KubeCluster, error) {
	name, err := validateClusterName(in.Name)
	if err != nil {
		return domain.KubeCluster{}, err
	}
	discovery, err := NormalizeNamespaces(in.DiscoveryNamespaces)
	if err != nil {
		return domain.KubeCluster{}, err
	}
	write, err := NormalizeNamespaces(in.WriteNamespaces)
	if err != nil {
		return domain.KubeCluster{}, err
	}
	apiServer, cred, err := s.candidateCredential(CandidateInput{
		AuthType: domain.KubeClusterAuthAPIToken, APIServer: in.APIServer, Token: in.Token, CAPEM: in.CAPEM,
	})
	if err != nil {
		return domain.KubeCluster{}, err
	}
	client, err := s.clientForCredential(apiServer, cred)
	if err != nil {
		return domain.KubeCluster{}, err
	}
	test := s.testClient(ctx, client)
	if test.Status != domain.KubeTestStatusOK {
		return domain.KubeCluster{}, apperr.Invalid("连接测试失败：" + test.Detail)
	}
	enc, err := s.encryptCredential(cred)
	if err != nil {
		return domain.KubeCluster{}, err
	}
	now := s.now().UTC()
	c := domain.KubeCluster{
		ID: domain.NewID("kcl"), Name: name, AuthType: domain.KubeClusterAuthAPIToken,
		APIServer: apiServer, DiscoveryNamespaces: discovery, WriteNamespaces: write,
		NamespacesInitialized: true, LastTestStatus: domain.KubeTestStatusOK,
		LastTestDetail: test.Detail, LastTestedAt: &now, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := db.CreateKubeCluster(ctx, tx, c, enc); err != nil {
		if db.IsUniqueViolation(err) {
			return domain.KubeCluster{}, apperr.Conflict("集群名称已存在")
		}
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	return s.Get(ctx, c.ID)
}

// ImportKubeconfig creates one connection per selected context. Every context
// is validated and tested before anything is written; the insert is atomic.
func (s *Service) ImportKubeconfig(ctx context.Context, actorID string, in ImportKubeconfigInput) ([]domain.KubeCluster, error) {
	if strings.TrimSpace(in.Kubeconfig) == "" {
		return nil, apperr.Invalid("请提供 kubeconfig YAML")
	}
	if len(in.Contexts) == 0 {
		return nil, apperr.Invalid("至少选择一个 context")
	}
	discovery, err := NormalizeNamespaces(in.DiscoveryNamespaces)
	if err != nil {
		return nil, err
	}
	write, err := NormalizeNamespaces(in.WriteNamespaces)
	if err != nil {
		return nil, err
	}
	type prepared struct {
		name      string
		apiServer string
		context   string
		cred      credentialEnvelope
		test      TestResult
	}
	preparedList := make([]prepared, 0, len(in.Contexts))
	names := map[string]bool{}
	contexts := map[string]bool{}
	for _, item := range in.Contexts {
		contextName := strings.TrimSpace(item.Context)
		if contextName == "" {
			return nil, apperr.Invalid("context 名称不能为空")
		}
		if contexts[contextName] {
			return nil, apperr.Invalid("context 重复选择: " + contextName)
		}
		contexts[contextName] = true
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = contextName
		}
		name, err := validateClusterName(name)
		if err != nil {
			return nil, err
		}
		if names[name] {
			return nil, apperr.Invalid("集群名称重复: " + name)
		}
		names[name] = true
		sel, err := kubeconfig.Select([]byte(in.Kubeconfig), contextName)
		if err != nil {
			return nil, apperr.Invalid(err.Error())
		}
		apiServer, cred, err := credentialFromKubeconfigSelection(sel)
		if err != nil {
			return nil, err
		}
		client, err := s.clientForCredential(apiServer, cred)
		if err != nil {
			return nil, err
		}
		test := s.testClient(ctx, client)
		if test.Status != domain.KubeTestStatusOK {
			return nil, apperr.Invalid("context " + contextName + " 连接测试失败：" + test.Detail)
		}
		preparedList = append(preparedList, prepared{
			name: name, apiServer: apiServer, context: contextName, cred: cred, test: test,
		})
	}

	now := s.now().UTC()
	created := make([]domain.KubeCluster, 0, len(preparedList))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, item := range preparedList {
		enc, err := s.encryptCredential(item.cred)
		if err != nil {
			return nil, err
		}
		c := domain.KubeCluster{
			ID: domain.NewID("kcl"), Name: item.name, AuthType: domain.KubeClusterAuthKubeconfig,
			APIServer: item.apiServer, KubeconfigContext: item.context,
			DiscoveryNamespaces: discovery, WriteNamespaces: write, NamespacesInitialized: true,
			LastTestStatus: domain.KubeTestStatusOK, LastTestDetail: item.test.Detail,
			LastTestedAt: &now, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
		}
		if err := db.CreateKubeCluster(ctx, tx, c, enc); err != nil {
			if db.IsUniqueViolation(err) {
				return nil, apperr.Conflict("集群名称已存在: " + item.name)
			}
			return nil, apperr.Internal(err)
		}
		created = append(created, c)
	}
	if err := tx.Commit(); err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]domain.KubeCluster, 0, len(created))
	for _, c := range created {
		got, err := s.Get(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	return out, nil
}

// Update changes names, namespace allowlists and optionally rotates
// credentials. The API server and authentication method are immutable.
func (s *Service) Update(ctx context.Context, id string, in UpdateInput) (domain.KubeCluster, error) {
	current, err := s.Get(ctx, id)
	if err != nil {
		return domain.KubeCluster{}, err
	}
	updated := current
	if in.Name != nil {
		name, err := validateClusterName(*in.Name)
		if err != nil {
			return domain.KubeCluster{}, err
		}
		updated.Name = name
	}
	if in.DiscoveryNamespaces != nil {
		discovery, err := NormalizeNamespaces(*in.DiscoveryNamespaces)
		if err != nil {
			return domain.KubeCluster{}, err
		}
		updated.DiscoveryNamespaces = discovery
	}
	if in.WriteNamespaces != nil {
		write, err := NormalizeNamespaces(*in.WriteNamespaces)
		if err != nil {
			return domain.KubeCluster{}, err
		}
		updated.WriteNamespaces = write
	}

	hasCredentialInput := in.Token != nil || in.CAPEM != nil || in.Kubeconfig != nil || in.Context != nil
	var newCred *credentialEnvelope
	var testRes *TestResult
	if hasCredentialInput {
		if current.AuthType == domain.KubeClusterAuthInCluster {
			return domain.KubeCluster{}, apperr.Invalid("内置集群连接不接受手动凭据")
		}
		if current.AuthType == domain.KubeClusterAuthKubeconfig {
			if in.Token != nil || in.CAPEM != nil {
				return domain.KubeCluster{}, apperr.Invalid("该连接使用 kubeconfig，请提交完整的 kubeconfig 以轮换凭据")
			}
			if in.Kubeconfig == nil || strings.TrimSpace(*in.Kubeconfig) == "" {
				return domain.KubeCluster{}, apperr.Invalid("轮换 kubeconfig 凭据时必须提交完整文件")
			}
			contextName := ""
			if in.Context != nil {
				contextName = strings.TrimSpace(*in.Context)
			}
			sel, err := kubeconfig.Select([]byte(*in.Kubeconfig), contextName)
			if err != nil {
				return domain.KubeCluster{}, apperr.Invalid(err.Error())
			}
			apiServer, cred, err := credentialFromKubeconfigSelection(sel)
			if err != nil {
				return domain.KubeCluster{}, err
			}
			if current.APIServer != "" && apiServer != current.APIServer {
				return domain.KubeCluster{}, apperr.Invalid("新的 kubeconfig 指向了不同的 API Server；请新建集群连接而不是修改现有连接")
			}
			client, err := s.clientForCredential(apiServer, cred)
			if err != nil {
				return domain.KubeCluster{}, err
			}
			test := s.testClient(ctx, client)
			if test.Status != domain.KubeTestStatusOK {
				return domain.KubeCluster{}, apperr.Invalid("连接测试失败：" + test.Detail)
			}
			updated.KubeconfigContext = sel.ContextName
			newCred = &cred
			testRes = &test
		} else if current.AuthType == domain.KubeClusterAuthAPIToken {
			if in.Kubeconfig != nil || in.Context != nil {
				return domain.KubeCluster{}, apperr.Invalid("该连接使用 API Token，不能提交 kubeconfig")
			}
			var cred credentialEnvelope
			if in.Token == nil || in.CAPEM == nil {
				// Omitted parts come from the stored credential. Supplying both a
				// new token and a new CA also serves as recovery when the old
				// envelope can no longer be decrypted.
				loaded, err := s.loadCredential(ctx, current)
				if err != nil {
					if in.Token == nil {
						return domain.KubeCluster{}, err
					}
					// A new token can still recover a corrupt envelope; the
					// connection test below fails if the old server actually
					// required a custom CA the caller did not supply.
				} else {
					cred = loaded
				}
			}
			if in.Token != nil {
				token, err := normalizeToken(*in.Token)
				if err != nil {
					return domain.KubeCluster{}, err
				}
				cred.Token = token
			}
			if in.CAPEM != nil {
				ca, err := encodeCAPEM(*in.CAPEM)
				if err != nil {
					return domain.KubeCluster{}, err
				}
				cred.CAPEM = ca
			}
			client, err := s.clientForCredential(current.APIServer, cred)
			if err != nil {
				return domain.KubeCluster{}, err
			}
			test := s.testClient(ctx, client)
			if test.Status != domain.KubeTestStatusOK {
				return domain.KubeCluster{}, apperr.Invalid("连接测试失败：" + test.Detail)
			}
			newCred = &cred
			testRes = &test
		} else {
			return domain.KubeCluster{}, apperr.Invalid("未知的集群认证方式")
		}
	}

	now := s.now().UTC()
	updated.UpdatedAt = now
	updated.NamespacesInitialized = true
	if testRes != nil {
		updated.LastTestStatus = domain.KubeTestStatusOK
		updated.LastTestDetail = testRes.Detail
		updated.LastTestedAt = testRes.TestedAt
	}
	var enc string
	if newCred != nil {
		enc, err = s.encryptCredential(*newCred)
		if err != nil {
			return domain.KubeCluster{}, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := db.UpdateKubeClusterMetadata(ctx, tx, updated); err != nil {
		if db.IsUniqueViolation(err) {
			return domain.KubeCluster{}, apperr.Conflict("集群名称已存在")
		}
		if errors.Is(err, db.ErrKubeClusterNotFound) {
			return domain.KubeCluster{}, apperr.NotFound("集群连接不存在")
		}
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	if newCred != nil {
		if err := db.ReplaceKubeClusterCredential(ctx, tx, id, enc, now); err != nil {
			return domain.KubeCluster{}, apperr.Internal(err)
		}
		if err := db.UpdateKubeClusterTestResult(ctx, tx, id, updated.LastTestStatus, updated.LastTestDetail, now); err != nil {
			return domain.KubeCluster{}, apperr.Internal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.KubeCluster{}, apperr.Internal(err)
	}
	s.invalidate(id)
	return s.Get(ctx, id)
}

// Delete removes a page-added connection without touching cluster resources.
// The built-in connection and connections still referenced by associations
// cannot be deleted.
func (s *Service) Delete(ctx context.Context, id string) error {
	c, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if c.BuiltIn() {
		return apperr.Conflict("内置当前集群连接不可删除")
	}
	if c.AssociationCount > 0 {
		return apperr.Conflict(fmt.Sprintf("该集群仍关联了 %d 个 Kagent/Agentgateway，请先解除关联", c.AssociationCount))
	}
	if err := db.DeleteKubeCluster(ctx, s.db, c.ID); err != nil {
		if db.IsForeignKeyViolation(err) {
			return apperr.Conflict("该集群仍被关联引用，请先解除关联")
		}
		if errors.Is(err, db.ErrKubeClusterNotFound) {
			return apperr.NotFound("集群连接不存在")
		}
		return apperr.Internal(err)
	}
	s.invalidate(id)
	return nil
}
