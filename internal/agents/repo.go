package agents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// ErrNotFound is returned when an agent id does not exist.
var ErrNotFound = apperr.NotFound("Agent 不存在")

// ErrSourceConflict is returned when a sync tries to link an agent that is
// already owned by a different source. Ownership is claimed atomically in
// updateSourceLink so two concurrent syncs cannot steal each other's agents.
var ErrSourceConflict = errors.New("agent is already owned by another source")

const agentColumns = `a.id, a.name, a.description, a.url, a.card_url, a.card_json, a.protocol_version,
	a.transport, a.status, a.status_detail, a.access_mode, a.a2a_cli_enabled, a.auth_type, a.auth_header_name, a.auth_secret_enc,
	a.source_id, a.source_ref, a.source_state, a.source_meta,
	COALESCE(s.name, ''), COALESCE(s.kind, ''), COALESCE(s.cluster_id, ''),
	a.created_by, a.created_at, a.updated_at, a.last_checked_at`

const agentFrom = ` FROM agents a LEFT JOIN agent_sources s ON s.id = a.source_id`

type repo struct {
	db *sql.DB
}

func (r *repo) list(ctx context.Context) ([]domain.Agent, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+agentColumns+agentFrom+` ORDER BY a.created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	defer rows.Close()
	var out []domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// listBySource returns only the agents linked to one source. The source detail
// page must not load the whole directory (including every card) to filter.
func (r *repo) listBySource(ctx context.Context, sourceID string) ([]domain.Agent, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+agentColumns+agentFrom+
		` WHERE a.source_id = ? ORDER BY a.created_at DESC`, sourceID)
	if err != nil {
		return nil, fmt.Errorf("list agents by source: %w", err)
	}
	defer rows.Close()
	var out []domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *repo) get(ctx context.Context, id string) (*domain.Agent, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+agentColumns+agentFrom+` WHERE a.id = ?`, id)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (r *repo) getByURL(ctx context.Context, url string) (*domain.Agent, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+agentColumns+agentFrom+` WHERE a.url = ?`, url)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (r *repo) getByName(ctx context.Context, name string) (*domain.Agent, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+agentColumns+agentFrom+
		` WHERE LOWER(a.name) = LOWER(?) ORDER BY a.created_at ASC LIMIT 1`, name)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// insert creates an agent. An empty access_mode means the historical default
// ('open'); a source import passes the source's default explicitly.
func (r *repo) insert(ctx context.Context, a domain.Agent) error {
	accessMode := a.AccessMode
	if accessMode == "" {
		accessMode = domain.AgentAccessOpen
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO agents (
		id, name, description, url, card_url, card_json, protocol_version, transport,
		status, status_detail, access_mode, auth_type, auth_header_name, auth_secret_enc,
		source_id, source_ref, source_state, source_meta,
		created_by, created_at, updated_at, last_checked_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.Name, a.Description, a.URL, a.CardURL, a.CardJSON, a.ProtocolVersion, a.Transport,
		a.Status, a.StatusDetail, accessMode, a.AuthType, a.AuthHeaderName, a.AuthSecretEnc,
		nullableString(a.SourceID), a.SourceRef, a.SourceState, a.SourceMeta,
		nullableString(a.CreatedBy), domain.MS(a.CreatedAt), domain.MS(a.UpdatedAt),
		nullableTime(a.LastCheckedAt),
	)
	if err != nil {
		return fmt.Errorf("insert agent: %w", err)
	}
	return nil
}

// update writes the card/auth metadata of an agent. access_mode is not touched
// here so editing an agent never resets its ACL; db.ReplaceAgentAccess owns it.
func (r *repo) update(ctx context.Context, a domain.Agent) error {
	res, err := r.db.ExecContext(ctx, `UPDATE agents SET
		name = ?, description = ?, url = ?, card_url = ?, card_json = ?,
		protocol_version = ?, transport = ?, status = ?, status_detail = ?,
		auth_type = ?, auth_header_name = ?, auth_secret_enc = ?,
		updated_at = ?, last_checked_at = ?
		WHERE id = ?`,
		a.Name, a.Description, a.URL, a.CardURL, a.CardJSON,
		a.ProtocolVersion, a.Transport, a.Status, a.StatusDetail,
		a.AuthType, a.AuthHeaderName, a.AuthSecretEnc,
		domain.MS(a.UpdatedAt), nullableTime(a.LastCheckedAt), a.ID,
	)
	if err != nil {
		return fmt.Errorf("update agent: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// setA2ACLIEnabled toggles the inbound a2a CLI switch without touching the
// card/auth metadata. The admin endpoint owns the audit entry.
func (r *repo) setA2ACLIEnabled(ctx context.Context, id string, enabled bool, now time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE agents SET a2a_cli_enabled = ?, updated_at = ? WHERE id = ?`,
		enabled, domain.MS(now), id)
	if err != nil {
		return fmt.Errorf("update agent a2a cli flag: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// updateSourceLink writes the discovery link of an agent. It is the only
// writer of source_* columns; update() intentionally leaves them untouched so
// a manual PATCH cannot clobber the kagent association.
func (r *repo) updateSourceLink(ctx context.Context, a domain.Agent) error {
	res, err := r.db.ExecContext(ctx, `UPDATE agents SET
		source_id = ?, source_ref = ?, source_state = ?, source_meta = ?,
		description = ?, url = ?, card_url = ?, auth_type = ?, auth_header_name = ?, auth_secret_enc = ?,
		status = ?, status_detail = ?, updated_at = ?
		WHERE id = ? AND (source_id IS NULL OR source_id = ?)`,
		nullableString(a.SourceID), a.SourceRef, a.SourceState, a.SourceMeta,
		a.Description, a.URL, a.CardURL, a.AuthType, a.AuthHeaderName, a.AuthSecretEnc,
		a.Status, a.StatusDetail, domain.MS(a.UpdatedAt), a.ID, a.SourceID,
	)
	if err != nil {
		return fmt.Errorf("update agent source link: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var current sql.NullString
		lookupErr := r.db.QueryRowContext(ctx, `SELECT source_id FROM agents WHERE id = ?`, a.ID).Scan(&current)
		if errors.Is(lookupErr, sql.ErrNoRows) {
			return ErrNotFound
		}
		if lookupErr != nil {
			return fmt.Errorf("inspect agent source owner: %w", lookupErr)
		}
		if current.Valid && current.String != "" && current.String != a.SourceID {
			return ErrSourceConflict
		}
		return ErrNotFound
	}
	return nil
}

func (r *repo) delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete agent: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *repo) countConversations(ctx context.Context, agentID string) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM conversations WHERE agent_id = ?`, agentID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count conversations: %w", err)
	}
	return n, nil
}

func (r *repo) countMCPServers(ctx context.Context, agentID string) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mcp_servers WHERE agent_id = ?`, agentID).Scan(&n); err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return 0, nil
		}
		return 0, fmt.Errorf("count mcp servers: %w", err)
	}
	return n, nil
}

func (r *repo) defaultAgent(ctx context.Context) (*domain.Agent, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+agentColumns+agentFrom+`
		ORDER BY CASE a.status WHEN 'online' THEN 0 WHEN 'unknown' THEN 1 ELSE 2 END, a.created_at ASC
		LIMIT 1`)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

func scanAgent(row scanner) (domain.Agent, error) {
	var (
		a             domain.Agent
		createdAt     int64
		updatedAt     int64
		lastCheckedAt sql.NullInt64
		createdBy     sql.NullString
		sourceID      sql.NullString
	)
	err := row.Scan(
		&a.ID, &a.Name, &a.Description, &a.URL, &a.CardURL, &a.CardJSON, &a.ProtocolVersion,
		&a.Transport, &a.Status, &a.StatusDetail, &a.AccessMode, &a.A2ACLIEnabled,
		&a.AuthType, &a.AuthHeaderName, &a.AuthSecretEnc,
		&sourceID, &a.SourceRef, &a.SourceState, &a.SourceMeta, &a.SourceName, &a.SourceKind, &a.SourceClusterID,
		&createdBy, &createdAt, &updatedAt, &lastCheckedAt,
	)
	if err != nil {
		return domain.Agent{}, err
	}
	a.SourceID = sourceID.String
	a.CreatedBy = createdBy.String
	a.CreatedAt = domain.Time(createdAt)
	a.UpdatedAt = domain.Time(updatedAt)
	if lastCheckedAt.Valid {
		t := domain.Time(lastCheckedAt.Int64)
		a.LastCheckedAt = &t
	}
	return a, nil
}

func nullableString(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nullableTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return domain.MS(*t)
}
