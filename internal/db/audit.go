package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// InsertAuditLog appends one audit row. Audit rows are never updated.
func InsertAuditLog(ctx context.Context, q DBTX, l domain.AuditLog) error {
	if l.ID == "" || l.Action == "" {
		return fmt.Errorf("insert audit log: missing required fields")
	}
	if l.ActorType == "" {
		l.ActorType = "user"
	}
	if l.Outcome == "" {
		l.Outcome = domain.AuditOutcomeSuccess
	}
	created := l.CreatedAt
	if created.IsZero() {
		created = domain.Now()
	}
	var actor any
	if l.ActorUserID != "" {
		actor = l.ActorUserID
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO audit_logs
		(id, actor_user_id, actor_type, action, target_type, target_id, outcome,
		 reason, ip, user_agent, detail_json, trace_id, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, actor, l.ActorType, l.Action, l.TargetType, l.TargetID, l.Outcome,
		l.Reason, l.IP, l.UserAgent, l.DetailJSON, l.TraceID, domain.MS(created)); err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}

// AuditQuery filters the audit log list. Zero values mean "no filter".
// FromMS/ToMS are inclusive UTC millisecond bounds.
type AuditQuery struct {
	Action  string
	Outcome string
	Actor   string // matches actor user id, name or email
	FromMS  int64
	ToMS    int64
	Cursor  string // last seen audit id (UUIDv7, time ordered)
	Limit   int
}

// AuditRow is one audit row plus the actor's display name.
type AuditRow struct {
	domain.AuditLog
	ActorName string
}

// ListAuditLogs returns audit rows newest first. When Limit is positive at most
// Limit rows are returned; callers that page should request Limit+1 and trim.
func ListAuditLogs(ctx context.Context, q DBTX, aq AuditQuery) ([]AuditRow, error) {
	where := []string{"1=1"}
	args := make([]any, 0, 8)
	if aq.Action != "" {
		where = append(where, "al.action = ?")
		args = append(args, aq.Action)
	}
	if aq.Outcome != "" {
		where = append(where, "al.outcome = ?")
		args = append(args, aq.Outcome)
	}
	if aq.Actor != "" {
		like := "%" + escapeLike(aq.Actor) + "%"
		where = append(where, "(al.actor_user_id = ? OR LOWER(u.name) LIKE LOWER(?) ESCAPE '\\' OR LOWER(u.email) LIKE LOWER(?) ESCAPE '\\')")
		args = append(args, aq.Actor, like, like)
	}
	if aq.FromMS > 0 {
		where = append(where, "al.created_at >= ?")
		args = append(args, aq.FromMS)
	}
	if aq.ToMS > 0 {
		where = append(where, "al.created_at <= ?")
		args = append(args, aq.ToMS)
	}
	if aq.Cursor != "" {
		where = append(where, "al.id < ?")
		args = append(args, aq.Cursor)
	}
	query := `SELECT al.id, al.actor_user_id, COALESCE(u.name, ''), al.actor_type,
		al.action, al.target_type, al.target_id, al.outcome, al.reason, al.ip,
		al.user_agent, al.detail_json, al.trace_id, al.created_at
		FROM audit_logs al
		LEFT JOIN users u ON u.id = al.actor_user_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY al.id DESC`
	if aq.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, aq.Limit)
	}

	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit logs: %w", err)
	}
	defer rows.Close()

	var out []AuditRow
	for rows.Next() {
		var (
			row     AuditRow
			actorID sql.NullString
			created int64
		)
		if err := rows.Scan(
			&row.ID, &actorID, &row.ActorName, &row.ActorType, &row.Action,
			&row.TargetType, &row.TargetID, &row.Outcome, &row.Reason, &row.IP,
			&row.UserAgent, &row.DetailJSON, &row.TraceID, &created,
		); err != nil {
			return nil, fmt.Errorf("scan audit log: %w", err)
		}
		row.ActorUserID = actorID.String
		row.CreatedAt = domain.Time(created)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list audit logs: %w", err)
	}
	return out, nil
}

// escapeLike escapes LIKE wildcards so a user-supplied actor filter is matched
// literally.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
