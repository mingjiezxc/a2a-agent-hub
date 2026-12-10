package wiring

import (
	"context"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/lark"
)

// LoginAppAdapter exposes the Lark service's decrypted login app through the
// narrow interface consumed by internal/auth.
type LoginAppAdapter struct {
	Lark *lark.Service
}

func (a LoginAppAdapter) LoginApp(ctx context.Context) (*auth.LarkApp, error) {
	if a.Lark == nil {
		return nil, auth.ErrNoLoginApp
	}
	app, err := a.Lark.LoginCredentials(ctx)
	if err != nil {
		return nil, err
	}
	return &auth.LarkApp{
		ID:          app.ID,
		AppID:       app.AppID,
		AppSecret:   app.AppSecret,
		Brand:       app.Brand,
		UseForLogin: app.UseForLogin,
	}, nil
}

// BotUsers adapts auth.Service to the Lark bot's just-in-time user provider.
type BotUsers struct {
	Auth *auth.Service
}

func (a BotUsers) UpsertBotUser(ctx context.Context, openID, unionID, userID, name string) (domain.User, error) {
	return a.Auth.UpsertBotUser(ctx, openID, unionID, userID, name)
}
