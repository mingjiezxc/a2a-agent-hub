package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// ErrLarkAppNotFound is returned when no lark_apps row matches the lookup.
var ErrLarkAppNotFound = errors.New("db: lark app not found")

// ErrLarkAppDuplicate is returned when the Lark app_id is already registered.
var ErrLarkAppDuplicate = errors.New("db: lark app app_id already registered")

// LarkAppRepo stores Lark/Feishu app bots. Secret columns hold secrets.Box
// ciphertext and are never returned over the API.
type LarkAppRepo struct {
	db *sql.DB
}

func NewLarkAppRepo(sqlDB *sql.DB) *LarkAppRepo { return &LarkAppRepo{db: sqlDB} }

const larkAppColumns = `id, name, app_id, app_secret_enc, verification_token_enc, encrypt_key_enc,
	mode, brand, use_for_login, COALESCE(default_agent_id, ''), COALESCE(agent_ids_json, '[]'),
	bot_open_id, bot_name, status, status_detail, enabled, created_at, updated_at`

type larkRowScanner interface {
	Scan(dest ...any) error
}

func scanLarkApp(row larkRowScanner) (domain.LarkApp, error) {
	var (
		app     domain.LarkApp
		login   int
		enabled int
		created int64
		updated int64
	)
	err := row.Scan(
		&app.ID, &app.Name, &app.AppID, &app.AppSecretEnc, &app.VerificationTokenEnc,
		&app.EncryptKeyEnc, &app.Mode, &app.Brand, &login, &app.DefaultAgentID,
		&app.AgentIDsJSON, &app.BotOpenID, &app.BotName, &app.Status, &app.StatusDetail,
		&enabled, &created, &updated,
	)
	if err != nil {
		return domain.LarkApp{}, err
	}
	app.UseForLogin = login != 0
	app.Enabled = enabled != 0
	app.CreatedAt = domain.Time(created)
	app.UpdatedAt = domain.Time(updated)
	return app, nil
}

func isLarkUniqueError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint failed")
}

// List returns all apps ordered by creation time.
func (r *LarkAppRepo) List(ctx context.Context) ([]domain.LarkApp, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+larkAppColumns+` FROM lark_apps ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list lark apps: %w", err)
	}
	defer rows.Close()

	var out []domain.LarkApp
	for rows.Next() {
		app, err := scanLarkApp(rows)
		if err != nil {
			return nil, fmt.Errorf("scan lark app: %w", err)
		}
		out = append(out, app)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list lark apps: %w", err)
	}
	return out, nil
}

// Get returns one app by record id.
func (r *LarkAppRepo) Get(ctx context.Context, id string) (domain.LarkApp, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+larkAppColumns+` FROM lark_apps WHERE id = ?`, id)
	app, err := scanLarkApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LarkApp{}, ErrLarkAppNotFound
	}
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("get lark app: %w", err)
	}
	return app, nil
}

// GetByAppID returns one app by its Lark app_id (cli_...).
func (r *LarkAppRepo) GetByAppID(ctx context.Context, appID string) (domain.LarkApp, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+larkAppColumns+` FROM lark_apps WHERE app_id = ?`, appID)
	app, err := scanLarkApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LarkApp{}, ErrLarkAppNotFound
	}
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("get lark app by app_id: %w", err)
	}
	return app, nil
}

// LoginApp returns the single app marked use_for_login.
func (r *LarkAppRepo) LoginApp(ctx context.Context) (domain.LarkApp, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+larkAppColumns+` FROM lark_apps WHERE use_for_login = 1 LIMIT 1`)
	app, err := scanLarkApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LarkApp{}, ErrLarkAppNotFound
	}
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("get lark login app: %w", err)
	}
	return app, nil
}

// Create inserts a new app, keeping use_for_login unique.
func (r *LarkAppRepo) Create(ctx context.Context, app domain.LarkApp) (domain.LarkApp, error) {
	if app.CreatedAt.IsZero() {
		app.CreatedAt = domain.Now()
	}
	app.UpdatedAt = app.CreatedAt

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("create lark app: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if app.UseForLogin {
		if _, err := tx.ExecContext(ctx, `UPDATE lark_apps SET use_for_login = 0 WHERE use_for_login = 1`); err != nil {
			return domain.LarkApp{}, fmt.Errorf("clear lark login app: %w", err)
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO lark_apps
		(id, name, app_id, app_secret_enc, verification_token_enc, encrypt_key_enc, mode, brand,
		 use_for_login, default_agent_id, agent_ids_json, bot_open_id, bot_name, status,
		 status_detail, enabled, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		app.ID, app.Name, app.AppID, app.AppSecretEnc, app.VerificationTokenEnc, app.EncryptKeyEnc,
		app.Mode, app.Brand, boolToLarkInt(app.UseForLogin), nullableLarkString(app.DefaultAgentID),
		larkAgentIDsJSON(app.AgentIDsJSON), app.BotOpenID, app.BotName, app.Status,
		app.StatusDetail, boolToLarkInt(app.Enabled),
		domain.MS(app.CreatedAt), domain.MS(app.UpdatedAt),
	)
	if err != nil {
		if isLarkUniqueError(err) {
			return domain.LarkApp{}, ErrLarkAppDuplicate
		}
		return domain.LarkApp{}, fmt.Errorf("insert lark app: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return domain.LarkApp{}, fmt.Errorf("create lark app: %w", err)
	}
	return app, nil
}

// Update replaces the mutable columns of an app, keeping use_for_login unique.
func (r *LarkAppRepo) Update(ctx context.Context, app domain.LarkApp) (domain.LarkApp, error) {
	app.UpdatedAt = domain.Now()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("update lark app: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if app.UseForLogin {
		if _, err := tx.ExecContext(ctx, `UPDATE lark_apps SET use_for_login = 0 WHERE use_for_login = 1 AND id <> ?`, app.ID); err != nil {
			return domain.LarkApp{}, fmt.Errorf("clear lark login app: %w", err)
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE lark_apps SET
			name = ?, app_id = ?, app_secret_enc = ?, verification_token_enc = ?, encrypt_key_enc = ?,
			mode = ?, brand = ?, use_for_login = ?, default_agent_id = ?, agent_ids_json = ?,
			bot_open_id = ?, bot_name = ?, status = ?, status_detail = ?, enabled = ?, updated_at = ?
		WHERE id = ?`,
		app.Name, app.AppID, app.AppSecretEnc, app.VerificationTokenEnc, app.EncryptKeyEnc,
		app.Mode, app.Brand, boolToLarkInt(app.UseForLogin), nullableLarkString(app.DefaultAgentID),
		larkAgentIDsJSON(app.AgentIDsJSON), app.BotOpenID, app.BotName, app.Status,
		app.StatusDetail, boolToLarkInt(app.Enabled),
		domain.MS(app.UpdatedAt), app.ID,
	)
	if err != nil {
		if isLarkUniqueError(err) {
			return domain.LarkApp{}, ErrLarkAppDuplicate
		}
		return domain.LarkApp{}, fmt.Errorf("update lark app: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("update lark app: %w", err)
	}
	if n == 0 {
		// The row may exist while unchanged on some drivers; confirm.
		var exists int
		if qerr := tx.QueryRowContext(ctx, `SELECT 1 FROM lark_apps WHERE id = ?`, app.ID).Scan(&exists); qerr != nil {
			return domain.LarkApp{}, ErrLarkAppNotFound
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.LarkApp{}, fmt.Errorf("update lark app: %w", err)
	}
	return app, nil
}

// Delete removes an app; bindings cascade.
func (r *LarkAppRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM lark_apps WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete lark app: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete lark app: %w", err)
	}
	if n == 0 {
		return ErrLarkAppNotFound
	}
	return nil
}

// SetEnabled toggles whether the bot manager should run the app.
func (r *LarkAppRepo) SetEnabled(ctx context.Context, id string, enabled bool) error {
	_, err := r.db.ExecContext(ctx, `UPDATE lark_apps SET enabled = ?, updated_at = ? WHERE id = ?`,
		boolToLarkInt(enabled), domain.MS(domain.Now()), id)
	if err != nil {
		return fmt.Errorf("set lark app enabled: %w", err)
	}
	return nil
}

// SetStatus records the live long-connection/API status.
func (r *LarkAppRepo) SetStatus(ctx context.Context, id, st, detail string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE lark_apps SET status = ?, status_detail = ?, updated_at = ? WHERE id = ?`,
		st, detail, domain.MS(domain.Now()), id)
	if err != nil {
		return fmt.Errorf("set lark app status: %w", err)
	}
	return nil
}

// SetBotInfo stores the bot identity fetched from the Lark API.
func (r *LarkAppRepo) SetBotInfo(ctx context.Context, id, botName, botOpenID string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE lark_apps SET bot_name = ?, bot_open_id = ?, updated_at = ? WHERE id = ?`,
		botName, botOpenID, domain.MS(domain.Now()), id)
	if err != nil {
		return fmt.Errorf("set lark app bot info: %w", err)
	}
	return nil
}

func boolToLarkInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// larkAgentIDsJSON defaults a blank binding column to an empty JSON array.
func larkAgentIDsJSON(v string) string {
	if strings.TrimSpace(v) == "" {
		return "[]"
	}
	return v
}

func nullableLarkString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// RotateCredentials replaces the credentials of an existing app row in place,
// keeping its id so conversations and chat bindings survive an app migration.
// Bot metadata and webhook secrets are cleared because they belong to the old
// Lark app; the caller must reconfigure them if the new app uses webhook mode.
func (r *LarkAppRepo) RotateCredentials(ctx context.Context, id, appID, appSecretEnc, name string, useForLogin bool) (domain.LarkApp, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(appID) == "" || strings.TrimSpace(appSecretEnc) == "" {
		return domain.LarkApp{}, fmt.Errorf("rotate lark app: id, app_id and secret are required")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("rotate lark app: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := domain.Now()
	if useForLogin {
		if _, err := tx.ExecContext(ctx, `UPDATE lark_apps SET use_for_login = 0 WHERE use_for_login = 1 AND id <> ?`, id); err != nil {
			return domain.LarkApp{}, fmt.Errorf("rotate lark app login flag: %w", err)
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE lark_apps SET
			app_id = ?, app_secret_enc = ?, name = CASE WHEN ? <> '' THEN ? ELSE name END,
			verification_token_enc = '', encrypt_key_enc = '',
			bot_open_id = '', bot_name = '', status = 'inactive', status_detail = '',
			enabled = 1, use_for_login = ?, updated_at = ?
		WHERE id = ?`,
		appID, appSecretEnc, strings.TrimSpace(name), strings.TrimSpace(name),
		boolToLarkInt(useForLogin), domain.MS(now), id,
	)
	if err != nil {
		if isLarkUniqueError(err) {
			return domain.LarkApp{}, ErrLarkAppDuplicate
		}
		return domain.LarkApp{}, fmt.Errorf("rotate lark app: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return domain.LarkApp{}, fmt.Errorf("rotate lark app: %w", err)
	}
	if n == 0 {
		return domain.LarkApp{}, ErrLarkAppNotFound
	}
	if err := tx.Commit(); err != nil {
		return domain.LarkApp{}, fmt.Errorf("rotate lark app: %w", err)
	}
	return r.Get(ctx, id)
}
