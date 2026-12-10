// Package groups manages hub user groups. A group is an admin-managed set of
// users that agent ACLs can reference in their allow/deny lists; a group flagged
// "default" receives every newly created user, so a fresh Lark user is
// authorized without a manual step.
package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const (
	// maxGroupMembers caps one membership list so a request cannot rewrite an
	// unbounded set.
	maxGroupMembers = 500
	// maxGroupNameRunes / maxGroupDescriptionRunes keep the console table and
	// audit detail readable.
	maxGroupNameRunes        = 64
	maxGroupDescriptionRunes = 200
)

// ErrNotFound is returned for an unknown group id.
var ErrNotFound = apperr.NotFound("用户组不存在")

// Deps are the service collaborators.
type Deps struct {
	DB     *sql.DB
	Audit  audit.Recorder
	Config *config.Config
}

// Actor is the caller recorded in audit entries.
type Actor struct {
	User      domain.User
	ActorType string
	IP        string
	UserAgent string
	TraceID   string
}

// Service manages user groups and their members.
type Service struct {
	db      *sql.DB
	audit   audit.Recorder
	config  *config.Config
	nowFunc func() time.Time
}

// NewService builds the groups service.
func NewService(d Deps) *Service {
	recorder := d.Audit
	if recorder == nil {
		recorder = audit.Noop{}
	}
	return &Service{db: d.DB, audit: recorder, config: d.Config, nowFunc: domain.Now}
}

// Input is the POST /api/groups payload.
type Input struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	IsDefault   bool     `json:"is_default"`
	MemberIDs   []string `json:"member_ids"`
}

// UpdateInput is the PATCH /api/groups/{id} payload. Omitted fields are kept;
// member_ids replaces the whole membership set when present, and an explicit
// empty list clears it.
type UpdateInput struct {
	Name        *string   `json:"name"`
	Description *string   `json:"description"`
	IsDefault   *bool     `json:"is_default"`
	MemberIDs   *[]string `json:"member_ids"`
}

// View is the admin representation of one group. Members is only filled by the
// detail endpoints.
type View struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	IsDefault   bool               `json:"is_default"`
	MemberCount int                `json:"member_count"`
	AgentCount  int                `json:"agent_count"`
	Members     []domain.UserBrief `json:"members"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// List returns every group ordered by name, without the member arrays.
func (s *Service) List(ctx context.Context) ([]View, error) {
	groups, err := db.ListUserGroups(ctx, s.db)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	views := make([]View, 0, len(groups))
	for _, group := range groups {
		views = append(views, viewOf(group))
	}
	return views, nil
}

// Get loads one group with its members.
func (s *Service) Get(ctx context.Context, id string) (View, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return View{}, ErrNotFound
	}
	group, err := s.load(ctx, id)
	if err != nil {
		return View{}, err
	}
	view := viewOf(group)
	members, err := db.ListUserGroupMembers(ctx, s.db, id)
	if err != nil {
		return View{}, apperr.Internal(err)
	}
	view.Members = members
	return view, nil
}

// Create validates and stores a group with its members.
func (s *Service) Create(ctx context.Context, actor Actor, in Input) (View, error) {
	name, err := validateName(in.Name)
	if err != nil {
		return View{}, err
	}
	description, err := validateDescription(in.Description)
	if err != nil {
		return View{}, err
	}
	if err := s.ensureNameAvailable(ctx, name, ""); err != nil {
		return View{}, err
	}
	memberIDs, err := s.validateMembers(ctx, in.MemberIDs)
	if err != nil {
		return View{}, err
	}

	now := s.nowFunc()
	group := domain.UserGroup{
		ID:          domain.NewID("grp"),
		Name:        name,
		Description: description,
		IsDefault:   in.IsDefault,
		CreatedBy:   actor.User.ID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	created, err := db.CreateUserGroup(ctx, s.db, group, memberIDs)
	if db.IsUniqueViolation(err) {
		return View{}, apperr.Conflict("已存在同名用户组")
	}
	if err != nil {
		return View{}, apperr.Internal(err)
	}

	s.record(ctx, actor, audit.ActionGroupCreate, created.ID, map[string]any{
		"name":         created.Name,
		"is_default":   created.IsDefault,
		"member_count": len(memberIDs),
		"member_ids":   memberIDs,
	})
	members, err := db.ListUserGroupMembers(ctx, s.db, created.ID)
	if err != nil {
		return View{}, apperr.Internal(err)
	}
	view := viewOf(created)
	view.Members = members
	return view, nil
}

// Update applies a partial update; member_ids replaces the whole set when it is
// present in the payload.
func (s *Service) Update(ctx context.Context, actor Actor, id string, in UpdateInput) (View, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return View{}, ErrNotFound
	}
	current, err := s.load(ctx, id)
	if err != nil {
		return View{}, err
	}

	name := current.Name
	if in.Name != nil {
		if name, err = validateName(*in.Name); err != nil {
			return View{}, err
		}
	}
	description := current.Description
	if in.Description != nil {
		if description, err = validateDescription(*in.Description); err != nil {
			return View{}, err
		}
	}
	isDefault := current.IsDefault
	if in.IsDefault != nil {
		isDefault = *in.IsDefault
	}
	if err := s.ensureNameAvailable(ctx, name, id); err != nil {
		return View{}, err
	}

	var memberIDs []string
	if in.MemberIDs != nil {
		if memberIDs, err = s.validateMembers(ctx, *in.MemberIDs); err != nil {
			return View{}, err
		}
	}

	updated, err := db.UpdateUserGroup(ctx, s.db, id, name, description, isDefault, memberIDs, actor.User.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return View{}, ErrNotFound
	}
	if db.IsUniqueViolation(err) {
		return View{}, apperr.Conflict("已存在同名用户组")
	}
	if err != nil {
		return View{}, apperr.Internal(err)
	}

	members, err := db.ListUserGroupMembers(ctx, s.db, id)
	if err != nil {
		return View{}, apperr.Internal(err)
	}
	view := viewOf(updated)
	view.Members = members
	// The audit records the stored member set, so a partial update still shows
	// who the group contains instead of null.
	storedIDs := make([]string, 0, len(members))
	for _, member := range members {
		storedIDs = append(storedIDs, member.ID)
	}
	s.record(ctx, actor, audit.ActionGroupUpdate, id, map[string]any{
		"name":         updated.Name,
		"is_default":   updated.IsDefault,
		"member_count": updated.MemberCount,
		"member_ids":   storedIDs,
	})
	return view, nil
}

// Delete removes a group and reports how many agent ACL entries it removed from.
func (s *Service) Delete(ctx context.Context, actor Actor, id string) (int, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return 0, ErrNotFound
	}
	current, err := s.load(ctx, id)
	if err != nil {
		return 0, err
	}
	affected, err := db.DeleteUserGroup(ctx, s.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, apperr.Internal(err)
	}
	s.record(ctx, actor, audit.ActionGroupDelete, id, map[string]any{
		"name":         current.Name,
		"is_default":   current.IsDefault,
		"member_count": current.MemberCount,
		"agent_count":  affected,
	})
	return affected, nil
}

// load resolves one group or the not-found sentinel.
func (s *Service) load(ctx context.Context, id string) (domain.UserGroup, error) {
	group, err := db.GetUserGroup(ctx, s.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.UserGroup{}, ErrNotFound
	}
	if err != nil {
		return domain.UserGroup{}, apperr.Internal(err)
	}
	return group, nil
}

// validateMembers trims, de-duplicates and validates the requested members.
func (s *Service) validateMembers(ctx context.Context, memberIDs []string) ([]string, error) {
	ids := normalizeIDs(memberIDs)
	if len(ids) > maxGroupMembers {
		return nil, apperr.Invalid(fmt.Sprintf("一个用户组最多 %d 名成员", maxGroupMembers))
	}
	if len(ids) == 0 {
		return ids, nil
	}
	missing, err := db.MissingUserIDs(ctx, s.db, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if len(missing) > 0 {
		return nil, apperr.Invalid("所选用户不存在或已被删除: " + truncate(strings.Join(missing, ", "), 200))
	}
	return ids, nil
}

// ensureNameAvailable rejects a case-insensitive duplicate name in Go so the
// behaviour is identical on SQLite (NOCASE folds ASCII only) and PostgreSQL
// (lower() folds Unicode). The unique index remains the concurrency guard.
func (s *Service) ensureNameAvailable(ctx context.Context, name, excludeID string) error {
	groups, err := db.ListUserGroups(ctx, s.db)
	if err != nil {
		return apperr.Internal(err)
	}
	for _, group := range groups {
		if group.ID == excludeID {
			continue
		}
		if strings.EqualFold(group.Name, name) {
			return apperr.Conflict("已存在同名用户组")
		}
	}
	return nil
}

func validateName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", apperr.Invalid("用户组名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxGroupNameRunes {
		return "", apperr.Invalid(fmt.Sprintf("用户组名称最多 %d 个字符", maxGroupNameRunes))
	}
	return name, nil
}

func validateDescription(raw string) (string, error) {
	description := strings.TrimSpace(raw)
	if utf8.RuneCountInString(description) > maxGroupDescriptionRunes {
		return "", apperr.Invalid(fmt.Sprintf("用户组描述最多 %d 个字符", maxGroupDescriptionRunes))
	}
	return description, nil
}

// normalizeIDs trims and de-duplicates ids while preserving first-seen order.
// The result is always non-nil so an empty request clears a set instead of
// meaning "keep".
func normalizeIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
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

func viewOf(group domain.UserGroup) View {
	return View{
		ID:          group.ID,
		Name:        group.Name,
		Description: group.Description,
		IsDefault:   group.IsDefault,
		MemberCount: group.MemberCount,
		AgentCount:  group.AgentCount,
		Members:     []domain.UserBrief{},
		CreatedAt:   group.CreatedAt,
		UpdatedAt:   group.UpdatedAt,
	}
}

func (s *Service) record(ctx context.Context, actor Actor, action, targetID string, detail map[string]any) {
	if s.audit == nil {
		return
	}
	actorType := actor.ActorType
	if actorType == "" {
		actorType = "user"
	}
	detailJSON := ""
	if len(detail) > 0 {
		if raw, err := json.Marshal(detail); err == nil {
			detailJSON = string(raw)
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		ActorUserID: actor.User.ID,
		ActorType:   actorType,
		Action:      action,
		TargetType:  "group",
		TargetID:    targetID,
		Outcome:     domain.AuditOutcomeSuccess,
		IP:          actor.IP,
		UserAgent:   truncate(actor.UserAgent, 300),
		DetailJSON:  detailJSON,
		TraceID:     actor.TraceID,
	})
}

// truncate limits a string by runes so multi-byte text is never cut mid-rune.
func truncate(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}
