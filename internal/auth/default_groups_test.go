package auth_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

func seedDefaultGroup(t *testing.T, env *testEnv, id, name string, isDefault bool) domain.UserGroup {
	t.Helper()
	now := domain.Now()
	group, err := db.CreateUserGroup(context.Background(), env.db, domain.UserGroup{
		ID: id, Name: name, IsDefault: isDefault, CreatedAt: now, UpdatedAt: now,
	}, nil)
	if err != nil {
		t.Fatalf("seed group %s: %v", id, err)
	}
	return group
}

func groupIDsOf(t *testing.T, env *testEnv, userID string) map[string]struct{} {
	t.Helper()
	ids, err := db.ListUserGroupIDs(context.Background(), env.db, userID)
	if err != nil {
		t.Fatalf("list group ids: %v", err)
	}
	return ids
}

// requireOnlyDefaultGroup asserts the user belongs to the default group and
// that the automatic membership carries no created_by.
func requireOnlyDefaultGroup(t *testing.T, env *testEnv, userID, defaultGroupID, plainGroupID string) {
	t.Helper()
	ids := groupIDsOf(t, env, userID)
	if _, ok := ids[defaultGroupID]; !ok {
		t.Fatalf("groups = %v, want the default group %s", ids, defaultGroupID)
	}
	if _, ok := ids[plainGroupID]; ok {
		t.Fatalf("groups = %v, a non-default group must not be joined", ids)
	}
	if len(ids) != 1 {
		t.Fatalf("groups = %v, want exactly the default group", ids)
	}
	var createdBy sql.NullString
	if err := env.db.QueryRowContext(context.Background(),
		`SELECT created_by FROM user_group_members WHERE user_id = ? AND group_id = ?`,
		userID, defaultGroupID).Scan(&createdBy); err != nil {
		t.Fatalf("read created_by: %v", err)
	}
	if createdBy.Valid {
		t.Fatalf("automatic membership created_by = %q, want NULL", createdBy.String)
	}
}

func TestNewUsersJoinDefaultGroups(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	defaultGroup := seedDefaultGroup(t, env, "grp_default", "默认组", true)
	plainGroup := seedDefaultGroup(t, env, "grp_plain", "普通组", false)

	t.Run("oauth first login", func(t *testing.T) {
		user, _, err := env.svc.UpsertOAuthUser(ctx, auth.LarkUser{
			OpenID: "ou_oauth_new", UnionID: "on_oauth_new", Name: "OAuth 新用户",
		})
		if err != nil {
			t.Fatalf("oauth upsert: %v", err)
		}
		requireOnlyDefaultGroup(t, env, user.ID, defaultGroup.ID, plainGroup.ID)
	})

	t.Run("bot first contact", func(t *testing.T) {
		user, err := env.svc.UpsertBotUser(ctx, "ou_bot_new", "on_bot_new", "on_lark_new", "机器人新用户")
		if err != nil {
			t.Fatalf("bot upsert: %v", err)
		}
		requireOnlyDefaultGroup(t, env, user.ID, defaultGroup.ID, plainGroup.ID)
	})

	t.Run("dev login", func(t *testing.T) {
		user, err := env.svc.UpsertDevUser(ctx, "dev newbie")
		if err != nil {
			t.Fatalf("dev upsert: %v", err)
		}
		requireOnlyDefaultGroup(t, env, user.ID, defaultGroup.ID, plainGroup.ID)
	})

	t.Run("removed membership is not re-added on the next login", func(t *testing.T) {
		user, _, err := env.svc.UpsertOAuthUser(ctx, auth.LarkUser{
			OpenID: "ou_returning", UnionID: "on_returning", Name: "回访用户",
		})
		if err != nil {
			t.Fatalf("first login: %v", err)
		}
		if _, err := env.db.ExecContext(ctx,
			`DELETE FROM user_group_members WHERE user_id = ? AND group_id = ?`,
			user.ID, defaultGroup.ID); err != nil {
			t.Fatalf("remove membership: %v", err)
		}
		if _, _, err := env.svc.UpsertOAuthUser(ctx, auth.LarkUser{
			OpenID: "ou_returning", UnionID: "on_returning", Name: "回访用户",
		}); err != nil {
			t.Fatalf("second login: %v", err)
		}
		if ids := groupIDsOf(t, env, user.ID); len(ids) != 0 {
			t.Fatalf("groups after re-login = %v, want none (only new users join)", ids)
		}
	})

	t.Run("every default group is joined", func(t *testing.T) {
		second := seedDefaultGroup(t, env, "grp_default_2", "默认二", true)
		user, err := env.svc.UpsertBotUser(ctx, "ou_multi_default", "", "", "多默认组用户")
		if err != nil {
			t.Fatalf("bot upsert: %v", err)
		}
		ids := groupIDsOf(t, env, user.ID)
		for _, want := range []string{defaultGroup.ID, second.ID} {
			if _, ok := ids[want]; !ok {
				t.Fatalf("groups = %v, missing default group %s", ids, want)
			}
		}
		if _, ok := ids[plainGroup.ID]; ok {
			t.Fatalf("groups = %v, the plain group must not be joined", ids)
		}
	})
}

func TestNewUsersJoinNoGroupWithoutDefaults(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	plainGroup := seedDefaultGroup(t, env, "grp_only_plain", "唯一普通组", false)

	user, err := env.svc.UpsertDevUser(ctx, "no defaults")
	if err != nil {
		t.Fatalf("dev upsert: %v", err)
	}
	ids := groupIDsOf(t, env, user.ID)
	if len(ids) != 0 {
		t.Fatalf("groups = %v, want none without a default group", ids)
	}
	if _, ok := ids[plainGroup.ID]; ok {
		t.Fatalf("groups = %v, the plain group must not be joined", ids)
	}
}
