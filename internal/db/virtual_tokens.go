package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const virtualTokenColumns = `id, name, prefix, token_hash, actor_user_id, COALESCE(created_by, ''), created_at, updated_at, last_used_at, revoked_at`

type virtualTokenScanner interface {
	Scan(dest ...any) error
}

func scanVirtualToken(sc virtualTokenScanner) (domain.VirtualToken, error) {
	var (
		t                     domain.VirtualToken
		createdAt, updatedAt  int64
		lastUsedAt, revokedAt sql.NullInt64
	)
	if err := sc.Scan(
		&t.ID, &t.Name, &t.Prefix, &t.TokenHash, &t.ActorUserID, &t.CreatedBy,
		&createdAt, &updatedAt, &lastUsedAt, &revokedAt,
	); err != nil {
		return domain.VirtualToken{}, err
	}
	t.CreatedAt = domain.Time(createdAt)
	t.UpdatedAt = domain.Time(updatedAt)
	if lastUsedAt.Valid {
		v := domain.Time(lastUsedAt.Int64)
		t.LastUsedAt = &v
	}
	if revokedAt.Valid {
		v := domain.Time(revokedAt.Int64)
		t.RevokedAt = &v
	}
	return t, nil
}

// InsertVirtualTokenWithActor creates the hidden service identity, the token
// row and its explicit agent grants atomically.
func InsertVirtualTokenWithActor(ctx context.Context, sqlDB *sql.DB, t domain.VirtualToken, actor domain.User, agentIDs []string) error {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin virtual token transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := insertUser(ctx, tx, actor); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_tokens
		(id, name, prefix, token_hash, actor_user_id, created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		t.ID, t.Name, t.Prefix, t.TokenHash, t.ActorUserID, nullableString(t.CreatedBy),
		domain.MS(t.CreatedAt), domain.MS(t.UpdatedAt),
	); err != nil {
		return fmt.Errorf("insert virtual token: %w", err)
	}
	if err := replaceVirtualTokenAgents(ctx, tx, t.ID, agentIDs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit virtual token transaction: %w", err)
	}
	return nil
}

func replaceVirtualTokenAgents(ctx context.Context, q DBTX, tokenID string, agentIDs []string) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM virtual_token_agents WHERE virtual_token_id = ?`, tokenID); err != nil {
		return fmt.Errorf("clear virtual token agents: %w", err)
	}
	for _, agentID := range agentIDs {
		if _, err := q.ExecContext(ctx, `INSERT INTO virtual_token_agents (virtual_token_id, agent_id) VALUES (?, ?)`, tokenID, agentID); err != nil {
			return fmt.Errorf("insert virtual token agent %s: %w", agentID, err)
		}
	}
	return nil
}

// GetVirtualTokenByPrefix returns one token and its explicit agent grants.
func GetVirtualTokenByPrefix(ctx context.Context, q DBTX, prefix string) (domain.VirtualToken, error) {
	t, err := scanVirtualToken(q.QueryRowContext(ctx, `SELECT `+virtualTokenColumns+` FROM virtual_tokens WHERE prefix = ?`, prefix))
	if err != nil {
		return domain.VirtualToken{}, fmt.Errorf("get virtual token by prefix: %w", err)
	}
	if t.AgentIDs, err = listVirtualTokenAgents(ctx, q, t.ID); err != nil {
		return domain.VirtualToken{}, err
	}
	return t, nil
}

// GetVirtualTokenByID returns one token and its explicit agent grants.
func GetVirtualTokenByID(ctx context.Context, q DBTX, id string) (domain.VirtualToken, error) {
	t, err := scanVirtualToken(q.QueryRowContext(ctx, `SELECT `+virtualTokenColumns+` FROM virtual_tokens WHERE id = ?`, id))
	if err != nil {
		return domain.VirtualToken{}, fmt.Errorf("get virtual token: %w", err)
	}
	if t.AgentIDs, err = listVirtualTokenAgents(ctx, q, t.ID); err != nil {
		return domain.VirtualToken{}, err
	}
	return t, nil
}

// ListVirtualTokens returns every token, including revoked ones, newest first.
func ListVirtualTokens(ctx context.Context, q DBTX) ([]domain.VirtualToken, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+virtualTokenColumns+` FROM virtual_tokens ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list virtual tokens: %w", err)
	}
	defer rows.Close()
	var out []domain.VirtualToken
	for rows.Next() {
		t, err := scanVirtualToken(rows)
		if err != nil {
			return nil, fmt.Errorf("scan virtual token: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list virtual tokens: %w", err)
	}
	for i := range out {
		agents, err := listVirtualTokenAgents(ctx, q, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].AgentIDs = agents
	}
	return out, nil
}

func listVirtualTokenAgents(ctx context.Context, q DBTX, tokenID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT agent_id FROM virtual_token_agents WHERE virtual_token_id = ? ORDER BY agent_id`, tokenID)
	if err != nil {
		return nil, fmt.Errorf("list virtual token agents: %w", err)
	}
	defer rows.Close()
	agents := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan virtual token agent: %w", err)
		}
		agents = append(agents, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list virtual token agents: %w", err)
	}
	return agents, nil
}

// UpdateVirtualToken atomically updates the name and/or agent grants of an
// active token. It reports false when the token is missing or already revoked.
func UpdateVirtualToken(ctx context.Context, sqlDB *sql.DB, id string, name *string, agentIDs *[]string, now time.Time) (bool, error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin virtual token update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var actorUserID string
	var revokedAt sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT actor_user_id, revoked_at FROM virtual_tokens WHERE id = ? FOR UPDATE`, id).Scan(&actorUserID, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock virtual token: %w", err)
	}
	if revokedAt.Valid {
		return false, nil
	}
	if name != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE virtual_tokens SET name = ?, updated_at = ? WHERE id = ?`, *name, domain.MS(now), id); err != nil {
			return false, fmt.Errorf("update virtual token name: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ? AND source = ?`, *name, actorUserID, domain.UserSourceVirtual); err != nil {
			return false, fmt.Errorf("update virtual token actor name: %w", err)
		}
	}
	if agentIDs != nil {
		if err := replaceVirtualTokenAgents(ctx, tx, id, *agentIDs); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE virtual_tokens SET updated_at = ? WHERE id = ?`, domain.MS(now), id); err != nil {
		return false, fmt.Errorf("touch virtual token update: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit virtual token update: %w", err)
	}
	return true, nil
}

// RevokeVirtualToken marks a token revoked. It reports whether a row changed.
func RevokeVirtualToken(ctx context.Context, q DBTX, id string, revokedAt time.Time) (bool, error) {
	res, err := q.ExecContext(ctx, `UPDATE virtual_tokens SET revoked_at = ?, updated_at = ?
		WHERE id = ? AND revoked_at IS NULL`, domain.MS(revokedAt), domain.MS(revokedAt), id)
	if err != nil {
		return false, fmt.Errorf("revoke virtual token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("revoke virtual token rows: %w", err)
	}
	return n > 0, nil
}

// TouchVirtualTokenLastUsed records the most recent successful authentication.
func TouchVirtualTokenLastUsed(ctx context.Context, q DBTX, id string, at time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE virtual_tokens SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?)`, domain.MS(at), id, domain.MS(at))
	if err != nil {
		return fmt.Errorf("touch virtual token: %w", err)
	}
	return nil
}

// VirtualTokenAllowsAgent reports whether actorUserID belongs to an active
// virtual token that explicitly grants agentID.
func VirtualTokenAllowsAgent(ctx context.Context, q DBTX, actorUserID, agentID string) (bool, error) {
	var allowed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1
		FROM virtual_tokens t
		JOIN virtual_token_agents g ON g.virtual_token_id = t.id
		WHERE t.actor_user_id = ? AND t.revoked_at IS NULL AND g.agent_id = ?
	)`, strings.TrimSpace(actorUserID), strings.TrimSpace(agentID)).Scan(&allowed)
	if err != nil {
		return false, fmt.Errorf("virtual token allows agent: %w", err)
	}
	return allowed, nil
}

// VirtualTokenAllowedAgentIDs returns the explicit grants of the active token
// owned by actorUserID. A missing or revoked token yields an empty set.
func VirtualTokenAllowedAgentIDs(ctx context.Context, q DBTX, actorUserID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT g.agent_id
		FROM virtual_tokens t
		JOIN virtual_token_agents g ON g.virtual_token_id = t.id
		WHERE t.actor_user_id = ? AND t.revoked_at IS NULL
		ORDER BY g.agent_id`, strings.TrimSpace(actorUserID))
	if err != nil {
		return nil, fmt.Errorf("virtual token allowed agents: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan virtual token allowed agent: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("virtual token allowed agents: %w", err)
	}
	return ids, nil
}

func nullableString(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
