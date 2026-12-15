package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const kubeClusterColumns = `c.id, c.name, c.auth_type, c.api_server, c.kubeconfig_context,
	c.discovery_namespaces, c.write_namespaces, c.namespaces_initialized,
	c.last_test_status, c.last_test_detail, c.last_tested_at,
	COALESCE(c.created_by, ''), c.created_at, c.updated_at,
	EXISTS (SELECT 1 FROM kube_cluster_credentials k WHERE k.cluster_id = c.id),
	(SELECT COUNT(*) FROM agent_sources s WHERE s.cluster_id = c.id) +
	(SELECT COUNT(*) FROM agentgateway_sources g WHERE g.cluster_id = c.id)`

// ErrKubeClusterNotFound reports a missing Kube Admin connection.
var ErrKubeClusterNotFound = errors.New("kube cluster not found")

func decodeNamespaceList(raw string) []string {
	var out []string
	if raw == "" {
		return []string{}
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func encodeNamespaceList(list []string) string {
	if list == nil {
		list = []string{}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func scanKubeCluster(row rowScanner) (domain.KubeCluster, error) {
	var (
		c           domain.KubeCluster
		discovery   string
		write       string
		initialized int
		lastTestAt  sql.NullInt64
		createdAt   int64
		updatedAt   int64
	)
	if err := row.Scan(&c.ID, &c.Name, &c.AuthType, &c.APIServer, &c.KubeconfigContext,
		&discovery, &write, &initialized,
		&c.LastTestStatus, &c.LastTestDetail, &lastTestAt,
		&c.CreatedBy, &createdAt, &updatedAt,
		&c.CredentialConfigured, &c.AssociationCount); err != nil {
		return domain.KubeCluster{}, err
	}
	c.DiscoveryNamespaces = decodeNamespaceList(discovery)
	c.WriteNamespaces = decodeNamespaceList(write)
	c.NamespacesInitialized = initialized != 0
	if lastTestAt.Valid {
		v := domain.Time(lastTestAt.Int64)
		c.LastTestedAt = &v
	}
	c.CreatedAt = domain.Time(createdAt)
	c.UpdatedAt = domain.Time(updatedAt)
	return c, nil
}

// ListKubeClusters returns all connections in a stable order, built-in first.
func ListKubeClusters(ctx context.Context, q DBTX) ([]domain.KubeCluster, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+kubeClusterColumns+` FROM kube_clusters c
		ORDER BY c.created_at ASC, c.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list kube clusters: %w", err)
	}
	defer rows.Close()
	out := []domain.KubeCluster{}
	for rows.Next() {
		c, err := scanKubeCluster(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kube cluster: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetKubeCluster returns one connection by id.
func GetKubeCluster(ctx context.Context, q DBTX, id string) (domain.KubeCluster, error) {
	row := q.QueryRowContext(ctx, `SELECT `+kubeClusterColumns+` FROM kube_clusters c WHERE c.id = ?`, id)
	c, err := scanKubeCluster(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.KubeCluster{}, ErrKubeClusterNotFound
	}
	return c, err
}

// EnsureBuiltinKubeCluster inserts the fixed in-cluster row when missing. It
// never rewrites an existing row, so page edits survive restarts.
func EnsureBuiltinKubeCluster(ctx context.Context, q DBTX) error {
	now := domain.MS(time.Now())
	_, err := q.ExecContext(ctx, `INSERT INTO kube_clusters (
		id, name, auth_type, api_server, discovery_namespaces, write_namespaces,
		namespaces_initialized, last_test_status, created_at, updated_at
	) VALUES (?, '当前集群', 'in_cluster', '', '[]', '[]', 0, 'unknown', ?, ?)
	ON CONFLICT (id) DO NOTHING`, domain.KubeClusterBuiltInID, now, now)
	if err != nil {
		return fmt.Errorf("ensure builtin kube cluster: %w", err)
	}
	return nil
}

// SeedBuiltinKubeNamespaces copies the legacy environment allowlists into the
// built-in connection exactly once. It returns true when the seed was applied.
func SeedBuiltinKubeNamespaces(ctx context.Context, q DBTX, discovery, write []string, now time.Time) (bool, error) {
	res, err := q.ExecContext(ctx, `UPDATE kube_clusters SET
		discovery_namespaces = ?, write_namespaces = ?, namespaces_initialized = 1, updated_at = ?
		WHERE id = ? AND namespaces_initialized = 0`,
		encodeNamespaceList(discovery), encodeNamespaceList(write), domain.MS(now), domain.KubeClusterBuiltInID)
	if err != nil {
		return false, fmt.Errorf("seed builtin kube namespaces: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// CreateKubeCluster inserts a connection. The credential ciphertext is stored
// separately and may be empty for the built-in connection.
func CreateKubeCluster(ctx context.Context, q DBTX, c domain.KubeCluster, credentialEnc string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO kube_clusters (
		id, name, auth_type, api_server, kubeconfig_context,
		discovery_namespaces, write_namespaces, namespaces_initialized,
		last_test_status, last_test_detail, last_tested_at,
		created_by, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.Name, c.AuthType, c.APIServer, c.KubeconfigContext,
		encodeNamespaceList(c.DiscoveryNamespaces), encodeNamespaceList(c.WriteNamespaces), boolToInt(c.NamespacesInitialized),
		c.LastTestStatus, c.LastTestDetail, nullableMS(c.LastTestedAt),
		nullableSourceString(c.CreatedBy), domain.MS(c.CreatedAt), domain.MS(c.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert kube cluster: %w", err)
	}
	if credentialEnc != "" {
		if _, err := q.ExecContext(ctx, `INSERT INTO kube_cluster_credentials (cluster_id, credential_enc, updated_at)
			VALUES (?, ?, ?)`, c.ID, credentialEnc, domain.MS(c.UpdatedAt)); err != nil {
			return fmt.Errorf("insert kube cluster credential: %w", err)
		}
	}
	return nil
}

// UpdateKubeClusterMetadata rewrites mutable display settings and namespaces.
func UpdateKubeClusterMetadata(ctx context.Context, q DBTX, c domain.KubeCluster) error {
	res, err := q.ExecContext(ctx, `UPDATE kube_clusters SET
		name = ?, kubeconfig_context = ?, discovery_namespaces = ?, write_namespaces = ?,
		namespaces_initialized = 1, updated_at = ?
		WHERE id = ?`,
		c.Name, c.KubeconfigContext, encodeNamespaceList(c.DiscoveryNamespaces), encodeNamespaceList(c.WriteNamespaces),
		domain.MS(c.UpdatedAt), c.ID)
	if err != nil {
		return fmt.Errorf("update kube cluster metadata: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrKubeClusterNotFound
	}
	return nil
}

// ReplaceKubeClusterCredential stores a new encrypted credential envelope and
// bumps the cluster timestamp so cached clients are rebuilt.
func ReplaceKubeClusterCredential(ctx context.Context, q DBTX, id, credentialEnc string, updatedAt time.Time) error {
	_, err := q.ExecContext(ctx, `INSERT INTO kube_cluster_credentials (cluster_id, credential_enc, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT (cluster_id) DO UPDATE SET credential_enc = EXCLUDED.credential_enc, updated_at = EXCLUDED.updated_at`,
		id, credentialEnc, domain.MS(updatedAt))
	if err != nil {
		return fmt.Errorf("replace kube cluster credential: %w", err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE kube_clusters SET updated_at = ? WHERE id = ?`, domain.MS(updatedAt), id); err != nil {
		return fmt.Errorf("touch kube cluster: %w", err)
	}
	return nil
}

// UpdateKubeClusterTestResult records the latest saved-connection test.
func UpdateKubeClusterTestResult(ctx context.Context, q DBTX, id, status, detail string, testedAt time.Time) error {
	res, err := q.ExecContext(ctx, `UPDATE kube_clusters SET
		last_test_status = ?, last_test_detail = ?, last_tested_at = ?, updated_at = ?
		WHERE id = ?`, status, detail, domain.MS(testedAt), domain.MS(testedAt), id)
	if err != nil {
		return fmt.Errorf("update kube cluster test result: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrKubeClusterNotFound
	}
	return nil
}

// GetKubeClusterCredential returns the encrypted credential envelope. Callers
// must decrypt it and never expose the ciphertext or plaintext.
func GetKubeClusterCredential(ctx context.Context, q DBTX, id string) (string, error) {
	var enc string
	err := q.QueryRowContext(ctx, `SELECT credential_enc FROM kube_cluster_credentials WHERE cluster_id = ?`, id).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get kube cluster credential: %w", err)
	}
	return enc, nil
}

// DeleteKubeCluster removes a connection row; credentials cascade.
func DeleteKubeCluster(ctx context.Context, q DBTX, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM kube_clusters WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete kube cluster: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrKubeClusterNotFound
	}
	return nil
}
