package a2ainbound

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// taskStore persists A2A task documents and scopes every read to the caller
// and the agent endpoint they came through.
type taskStore struct {
	db  *sql.DB
	now func() time.Time
}

var _ taskstore.Store = (*taskStore)(nil)

func newTaskStore(sqlDB *sql.DB) *taskStore {
	return &taskStore{db: sqlDB, now: domain.Now}
}

func (s *taskStore) Create(ctx context.Context, task *a2a.Task) (taskstore.TaskVersion, error) {
	if task == nil || task.ID == "" || task.ContextID == "" {
		return taskstore.TaskVersionMissing, fmt.Errorf("%w: task id and context id are required", a2a.ErrInvalidParams)
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return taskstore.TaskVersionMissing, a2a.ErrUnauthenticated
	}
	agentID, ok := agentIDFrom(ctx)
	if !ok {
		return taskstore.TaskVersionMissing, a2a.ErrUnauthenticated
	}
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM conversations
		WHERE id = ? AND user_id = ? AND agent_id = ?`,
		task.ContextID, p.User.ID, agentID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return taskstore.TaskVersionMissing, fmt.Errorf("%w: conversation not found", a2a.ErrInvalidParams)
		}
		return taskstore.TaskVersionMissing, fmt.Errorf("verify a2a task conversation: %w", err)
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return taskstore.TaskVersionMissing, fmt.Errorf("marshal a2a task: %w", err)
	}
	now := s.now()
	_, err = s.db.ExecContext(ctx, `INSERT INTO a2a_tasks
		(id, user_id, agent_id, conversation_id, upstream_task_id, state, version, task_json, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		string(task.ID), p.User.ID, agentID, task.ContextID, "", string(task.Status.State), 1,
		string(raw), domain.MS(now), domain.MS(now))
	if err != nil {
		if db.IsUniqueViolation(err) {
			return taskstore.TaskVersionMissing, fmt.Errorf("%w: %v", taskstore.ErrTaskAlreadyExists, err)
		}
		return taskstore.TaskVersionMissing, fmt.Errorf("insert a2a task: %w", err)
	}
	return 1, nil
}

func (s *taskStore) Update(ctx context.Context, update *taskstore.UpdateRequest) (taskstore.TaskVersion, error) {
	if update == nil || update.Task == nil || update.Task.ID == "" {
		return taskstore.TaskVersionMissing, fmt.Errorf("%w: task is required", a2a.ErrInvalidParams)
	}
	userID, agentID, err := callerScope(ctx)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	raw, err := json.Marshal(update.Task)
	if err != nil {
		return taskstore.TaskVersionMissing, fmt.Errorf("marshal a2a task: %w", err)
	}
	now := s.now()
	upstreamTaskID, upstreamContextID := upstreamIDsFromEvent(update.Event)
	res, err := s.db.ExecContext(ctx, `UPDATE a2a_tasks SET
		task_json = ?, state = ?, version = version + 1,
		upstream_task_id = CASE WHEN ? <> '' THEN ? ELSE upstream_task_id END,
		upstream_context_id = CASE WHEN ? <> '' THEN ? ELSE upstream_context_id END,
		updated_at = ?
		WHERE id = ? AND version = ? AND user_id = ? AND agent_id = ?`,
		string(raw), string(update.Task.Status.State),
		upstreamTaskID, upstreamTaskID,
		upstreamContextID, upstreamContextID,
		domain.MS(now), string(update.Task.ID), int64(update.PrevVersion), userID, agentID)
	if err != nil {
		return taskstore.TaskVersionMissing, fmt.Errorf("update a2a task: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var one int
		lookupErr := s.db.QueryRowContext(ctx, `SELECT 1 FROM a2a_tasks
			WHERE id = ? AND user_id = ? AND agent_id = ?`,
			string(update.Task.ID), userID, agentID).Scan(&one)
		if errors.Is(lookupErr, sql.ErrNoRows) {
			return taskstore.TaskVersionMissing, a2a.ErrTaskNotFound
		}
		if lookupErr != nil {
			return taskstore.TaskVersionMissing, fmt.Errorf("inspect a2a task version: %w", lookupErr)
		}
		return taskstore.TaskVersionMissing, taskstore.ErrConcurrentModification
	}
	return update.PrevVersion + 1, nil
}

func (s *taskStore) Get(ctx context.Context, taskID a2a.TaskID) (*taskstore.StoredTask, error) {
	userID, agentID, err := callerScope(ctx)
	if err != nil {
		return nil, err
	}
	var (
		raw     string
		version taskstore.TaskVersion
		owner   string
	)
	err = s.db.QueryRowContext(ctx, `SELECT task_json, version, user_id FROM a2a_tasks
		WHERE id = ? AND user_id = ? AND agent_id = ?`,
		string(taskID), userID, agentID).Scan(&raw, &version, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, a2a.ErrTaskNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get a2a task: %w", err)
	}
	var task a2a.Task
	if err := json.Unmarshal([]byte(raw), &task); err != nil {
		return nil, fmt.Errorf("decode a2a task: %w", err)
	}
	return &taskstore.StoredTask{Task: &task, Version: version, User: owner}, nil
}

func (s *taskStore) List(ctx context.Context, req *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	if req == nil {
		req = &a2a.ListTasksRequest{}
	}
	userID, agentID, err := callerScope(ctx)
	if err != nil {
		return nil, err
	}
	if req.PageSize < 0 || req.PageSize > 100 {
		return nil, fmt.Errorf("%w: pageSize must be between 1 and 100", a2a.ErrInvalidParams)
	}
	pageSize := req.PageSize
	if pageSize == 0 {
		pageSize = 50
	}
	offset, err := decodePageToken(req.PageToken)
	if err != nil {
		return nil, err
	}
	where := ` WHERE user_id = ? AND agent_id = ?`
	args := []any{userID, agentID}
	if req.ContextID != "" {
		where += ` AND conversation_id = ?`
		args = append(args, req.ContextID)
	}
	if req.Status != a2a.TaskStateUnspecified {
		where += ` AND state = ?`
		args = append(args, string(req.Status))
	}
	if req.StatusTimestampAfter != nil {
		where += ` AND updated_at > ?`
		args = append(args, domain.MS(*req.StatusTimestampAfter))
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM a2a_tasks`+where, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count a2a tasks: %w", err)
	}
	pageArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT task_json FROM a2a_tasks`+where+
		` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return nil, fmt.Errorf("list a2a tasks: %w", err)
	}
	defer rows.Close()
	tasks := make([]*a2a.Task, 0, pageSize)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("scan a2a task: %w", err)
		}
		var task a2a.Task
		if err := json.Unmarshal([]byte(raw), &task); err != nil {
			return nil, fmt.Errorf("decode a2a task: %w", err)
		}
		trimTask(&task, req.HistoryLength, req.IncludeArtifacts)
		tasks = append(tasks, &task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	end := offset + len(tasks)
	next := ""
	if end < total {
		next = encodePageToken(end)
	}
	return &a2a.ListTasksResponse{
		Tasks:         tasks,
		TotalSize:     total,
		PageSize:      pageSize,
		NextPageToken: next,
	}, nil
}

// upstreamIDs returns the upstream task and context ids linked to a Hub task.
func (s *taskStore) upstreamIDs(ctx context.Context, taskID string) (string, string, error) {
	userID, agentID, err := callerScope(ctx)
	if err != nil {
		return "", "", err
	}
	var upstreamTask, upstreamContext string
	err = s.db.QueryRowContext(ctx, `SELECT upstream_task_id, upstream_context_id FROM a2a_tasks
		WHERE id = ? AND user_id = ? AND agent_id = ?`, taskID, userID, agentID).Scan(&upstreamTask, &upstreamContext)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", a2a.ErrTaskNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("load upstream task ids: %w", err)
	}
	return upstreamTask, upstreamContext, nil
}

func trimTask(task *a2a.Task, historyLength *int, includeArtifacts bool) {
	if !includeArtifacts {
		task.Artifacts = nil
	}
	if historyLength == nil || *historyLength < 0 || len(task.History) <= *historyLength {
		return
	}
	if *historyLength == 0 {
		task.History = nil
		return
	}
	task.History = task.History[len(task.History)-*historyLength:]
}

func encodePageToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid pageToken", a2a.ErrInvalidParams)
	}
	offset, err := strconv.Atoi(string(raw))
	if err != nil || offset < 0 {
		return 0, fmt.Errorf("%w: invalid pageToken", a2a.ErrInvalidParams)
	}
	return offset, nil
}

// taskMetaKey carries Hub-only facts on a status update event. The task store
// extracts the upstream task id from it so a resumed A2A task can continue the
// exact upstream task even when several tasks share a context.
const taskMetaKey = "a2a_agent_hub"

func upstreamIDsFromEvent(ev a2a.Event) (string, string) {
	if ev == nil {
		return "", ""
	}
	carrier, ok := ev.(a2a.MetadataCarrier)
	if !ok {
		return "", ""
	}
	meta := carrier.Meta()
	raw, ok := meta[taskMetaKey]
	if !ok {
		return "", ""
	}
	switch v := raw.(type) {
	case map[string]any:
		taskID, _ := v["upstream_task_id"].(string)
		contextID, _ := v["upstream_context_id"].(string)
		return taskID, contextID
	case map[string]string:
		return v["upstream_task_id"], v["upstream_context_id"]
	}
	return "", ""
}

func withTaskMeta(ev a2a.Event, upstreamTaskID, upstreamContextID string) {
	if upstreamTaskID == "" && upstreamContextID == "" {
		return
	}
	carrier, ok := ev.(a2a.MetadataCarrier)
	if !ok {
		return
	}
	carrier.SetMeta(taskMetaKey, map[string]any{
		"upstream_task_id":    upstreamTaskID,
		"upstream_context_id": upstreamContextID,
	})
}
