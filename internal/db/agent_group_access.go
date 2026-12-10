package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// AccessEffect is one decision input of an agent ACL: a direct user entry or a
// group entry. Kind is domain.AccessSubjectUser or domain.AccessSubjectGroup;
// Subject is the user id or the group id. Effect is allow or deny. The ACL
// evaluation resolves group subjects against the caller's memberships.
type AccessEffect struct {
	AgentID string
	Kind    string
	Subject string
	Effect  string
}

// ListAgentAccessEffects returns every allow/deny entry of one agent (users and
// groups) as bare decision inputs, without joining the user or group details.
// It is the cheap read on the authorization hot path.
func ListAgentAccessEffects(ctx context.Context, q DBTX, agentID string) ([]AccessEffect, error) {
	rows, err := q.QueryContext(ctx, `SELECT agent_id, '`+domain.AccessSubjectUser+`', user_id, effect
			FROM agent_access_entries WHERE agent_id = ?
		UNION ALL
		SELECT agent_id, '`+domain.AccessSubjectGroup+`', group_id, effect
			FROM agent_group_access_entries WHERE agent_id = ?
		ORDER BY 1, 2, 3, 4`, agentID, agentID)
	if err != nil {
		return nil, fmt.Errorf("list agent access effects %s: %w", agentID, err)
	}
	defer rows.Close()

	effects := []AccessEffect{}
	for rows.Next() {
		var e AccessEffect
		if err := rows.Scan(&e.AgentID, &e.Kind, &e.Subject, &e.Effect); err != nil {
			return nil, fmt.Errorf("scan agent access effect %s: %w", agentID, err)
		}
		effects = append(effects, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent access effects %s: %w", agentID, err)
	}
	return effects, nil
}

// ListAgentAccessEffectsForAgents returns the ACL effects of many agents at once,
// keyed by agent id, in one round trip. Agents without entries are absent from
// the map; an empty input returns an empty, non-nil map without touching the
// database.
func ListAgentAccessEffectsForAgents(ctx context.Context, q DBTX, agentIDs []string) (map[string][]AccessEffect, error) {
	grouped := make(map[string][]AccessEffect)
	ids := uniqueNonEmpty(agentIDs)
	if len(ids) == 0 {
		return grouped, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)*2)
	for i := range ids {
		placeholders[i] = "?"
	}
	for _, id := range ids {
		args = append(args, id)
	}
	for _, id := range ids {
		args = append(args, id)
	}

	rows, err := q.QueryContext(ctx, `SELECT agent_id, '`+domain.AccessSubjectUser+`', user_id, effect
			FROM agent_access_entries WHERE agent_id IN (`+strings.Join(placeholders, ",")+`)
		UNION ALL
		SELECT agent_id, '`+domain.AccessSubjectGroup+`', group_id, effect
			FROM agent_group_access_entries WHERE agent_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY 1, 2, 3, 4`, args...)
	if err != nil {
		return nil, fmt.Errorf("list agent access effects for agents: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var e AccessEffect
		if err := rows.Scan(&e.AgentID, &e.Kind, &e.Subject, &e.Effect); err != nil {
			return nil, fmt.Errorf("scan agent access effects for agents: %w", err)
		}
		grouped[e.AgentID] = append(grouped[e.AgentID], e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent access effects for agents: %w", err)
	}
	return grouped, nil
}

// agentGroupAccessColumns is the shared select list of the group ACL reader: the
// entry plus the group brief the admin console renders.
const agentGroupAccessColumns = `e.agent_id, e.group_id, e.effect, COALESCE(e.created_by, ''), e.created_at,
	COALESCE(g.id, ''), COALESCE(g.name, ''),
	(SELECT COUNT(*) FROM user_group_members m WHERE m.group_id = e.group_id)`

func scanAgentGroupAccessEntry(row rowScanner) (domain.AgentGroupAccessEntry, error) {
	var (
		entry     domain.AgentGroupAccessEntry
		createdAt int64
	)
	if err := row.Scan(&entry.AgentID, &entry.GroupID, &entry.Effect, &entry.CreatedBy, &createdAt,
		&entry.Group.ID, &entry.Group.Name, &entry.Group.MemberCount); err != nil {
		return domain.AgentGroupAccessEntry{}, err
	}
	entry.CreatedAt = domain.Time(createdAt)
	return entry, nil
}

// ListAgentGroupAccess returns the group entries of one agent with the resolved
// group brief (name and member count). It feeds the admin access view; an agent
// without entries returns an empty slice.
func ListAgentGroupAccess(ctx context.Context, q DBTX, agentID string) ([]domain.AgentGroupAccessEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentGroupAccessColumns+`
		FROM agent_group_access_entries e
		LEFT JOIN user_groups g ON g.id = e.group_id
		WHERE e.agent_id = ?
		ORDER BY e.created_at ASC, e.group_id ASC, e.effect ASC`, agentID)
	if err != nil {
		return nil, fmt.Errorf("list agent group access %s: %w", agentID, err)
	}
	defer rows.Close()

	entries := []domain.AgentGroupAccessEntry{}
	for rows.Next() {
		entry, err := scanAgentGroupAccessEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent group access %s: %w", agentID, err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent group access %s: %w", agentID, err)
	}
	return entries, nil
}
