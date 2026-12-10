package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// agentAccessEntryColumns is the shared select list of the ACL readers. The
// users join is LEFT OUTER so an entry whose user row disappeared (foreign keys
// disabled at runtime) still loads with an empty brief instead of failing. The
// brief carries the user label fields the admin picker and chips need.
const agentAccessEntryColumns = `e.agent_id, e.user_id, e.effect, COALESCE(e.created_by, ''), e.created_at,
	COALESCE(u.id, ''), COALESCE(u.lark_open_id, ''), COALESCE(u.name, ''), COALESCE(u.email, ''),
	COALESCE(u.avatar_url, ''), COALESCE(u.role, ''), COALESCE(u.source, ''), COALESCE(u.status, ''),
	COALESCE(u.created_at, 0), u.last_login_at`

func scanAgentAccessEntry(row rowScanner) (domain.AgentAccessEntry, error) {
	var (
		entry         domain.AgentAccessEntry
		createdAt     int64
		userCreatedAt int64
		userLastLogin sql.NullInt64
	)
	if err := row.Scan(
		&entry.AgentID, &entry.UserID, &entry.Effect, &entry.CreatedBy, &createdAt,
		&entry.User.ID, &entry.User.LarkOpenID, &entry.User.Name, &entry.User.Email,
		&entry.User.AvatarURL, &entry.User.Role, &entry.User.Source, &entry.User.Status,
		&userCreatedAt, &userLastLogin,
	); err != nil {
		return domain.AgentAccessEntry{}, err
	}
	entry.CreatedAt = domain.Time(createdAt)
	entry.User.CreatedAt = domain.Time(userCreatedAt)
	if userLastLogin.Valid {
		lastLogin := domain.Time(userLastLogin.Int64)
		entry.User.LastLoginAt = &lastLogin
	}
	return entry, nil
}

// ListAgentAccess returns the access mode of one agent together with its
// allow/deny entries. Entries carry the resolved user brief. A missing agent is
// reported as an error wrapping sql.ErrNoRows so callers can map it to 404.
func ListAgentAccess(ctx context.Context, q DBTX, agentID string) (string, []domain.AgentAccessEntry, error) {
	var mode string
	err := q.QueryRowContext(ctx, `SELECT access_mode FROM agents WHERE id = ?`, agentID).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("list agent access %s: %w", agentID, sql.ErrNoRows)
	}
	if err != nil {
		return "", nil, fmt.Errorf("list agent access %s: %w", agentID, err)
	}

	rows, err := q.QueryContext(ctx, `SELECT `+agentAccessEntryColumns+`
		FROM agent_access_entries e
		LEFT JOIN users u ON u.id = e.user_id
		WHERE e.agent_id = ?
		ORDER BY e.created_at ASC, e.user_id ASC, e.effect ASC`, agentID)
	if err != nil {
		return "", nil, fmt.Errorf("list agent access entries %s: %w", agentID, err)
	}
	defer rows.Close()

	entries := []domain.AgentAccessEntry{}
	for rows.Next() {
		entry, err := scanAgentAccessEntry(rows)
		if err != nil {
			return "", nil, fmt.Errorf("scan agent access entry %s: %w", agentID, err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return "", nil, fmt.Errorf("list agent access entries %s: %w", agentID, err)
	}
	return mode, entries, nil
}

// ListAgentAccessForAgents returns the ACL entries of many agents at once,
// keyed by agent id. Agents without entries are absent from the map (they are
// still open or restricted according to agents.access_mode). Empty input
// returns an empty, non-nil map without touching the database.
func ListAgentAccessForAgents(ctx context.Context, q DBTX, agentIDs []string) (map[string][]domain.AgentAccessEntry, error) {
	grouped := make(map[string][]domain.AgentAccessEntry)
	ids := uniqueNonEmpty(agentIDs)
	if len(ids) == 0 {
		return grouped, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}

	rows, err := q.QueryContext(ctx, `SELECT `+agentAccessEntryColumns+`
		FROM agent_access_entries e
		LEFT JOIN users u ON u.id = e.user_id
		WHERE e.agent_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY e.agent_id ASC, e.created_at ASC, e.user_id ASC, e.effect ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list agent access for agents: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		entry, err := scanAgentAccessEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent access for agents: %w", err)
		}
		grouped[entry.AgentID] = append(grouped[entry.AgentID], entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent access for agents: %w", err)
	}
	return grouped, nil
}

// ListAgentAccessModes returns the access mode of many agents keyed by agent
// id. Agents that do not exist are absent from the map. Callers use this to
// authorize against stored state instead of trusting an in-memory agent value.
func ListAgentAccessModes(ctx context.Context, q DBTX, agentIDs []string) (map[string]string, error) {
	modes := make(map[string]string)
	ids := uniqueNonEmpty(agentIDs)
	if len(ids) == 0 {
		return modes, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := q.QueryContext(ctx, `SELECT id, access_mode FROM agents WHERE id IN (`+
		strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("list agent access modes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, mode string
		if err := rows.Scan(&id, &mode); err != nil {
			return nil, fmt.Errorf("scan agent access mode: %w", err)
		}
		modes[id] = mode
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent access modes: %w", err)
	}
	return modes, nil
}

// ReplaceAgentAccess atomically replaces the whole ACL of one agent: it stores
// the mode on the agents row and rewrites every allow/deny entry in one
// transaction, so a partial policy is never visible. Duplicate
// (user, effect) pairs are collapsed. A missing agent is reported as an error
// wrapping sql.ErrNoRows; any other failure rolls the transaction back.
func ReplaceAgentAccess(ctx context.Context, sqlDB *sql.DB, agentID, mode string, entries []domain.AgentAccessEntry) error {
	if mode != domain.AgentAccessOpen && mode != domain.AgentAccessRestricted {
		return fmt.Errorf("replace agent access: invalid mode %q", mode)
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("replace agent access %s: %w", agentID, err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM agents WHERE id = ?`, agentID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("replace agent access %s: %w", agentID, sql.ErrNoRows)
	}
	if err != nil {
		return fmt.Errorf("replace agent access %s: %w", agentID, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_access_entries WHERE agent_id = ?`, agentID); err != nil {
		return fmt.Errorf("replace agent access %s: clear entries: %w", agentID, err)
	}

	now := domain.MS(domain.Now())
	seen := make(map[[2]string]struct{}, len(entries))
	for _, entry := range entries {
		userID := strings.TrimSpace(entry.UserID)
		if userID == "" {
			return fmt.Errorf("replace agent access %s: entry without user id", agentID)
		}
		effect := strings.TrimSpace(entry.Effect)
		if effect != domain.AgentAccessAllow && effect != domain.AgentAccessDeny {
			return fmt.Errorf("replace agent access %s: invalid effect %q", agentID, entry.Effect)
		}
		key := [2]string{userID, effect}
		if _, dupe := seen[key]; dupe {
			continue
		}
		seen[key] = struct{}{}
		createdAt := domain.MS(entry.CreatedAt)
		if createdAt == 0 {
			createdAt = now
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_access_entries
			(agent_id, user_id, effect, created_by, created_at) VALUES (?,?,?,?,?)`,
			agentID, userID, effect, nullableAccessString(entry.CreatedBy), createdAt); err != nil {
			return fmt.Errorf("replace agent access %s: insert entry: %w", agentID, err)
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE agents SET access_mode = ? WHERE id = ?`, mode, agentID); err != nil {
		return fmt.Errorf("replace agent access %s: store mode: %w", agentID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("replace agent access %s: %w", agentID, err)
	}
	return nil
}

// nullableAccessString maps an empty id to SQL NULL so the created_by foreign
// key keeps its ON DELETE SET NULL semantics.
func nullableAccessString(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

// uniqueNonEmpty trims and de-duplicates ids while preserving first-seen order.
func uniqueNonEmpty(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
