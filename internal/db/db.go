// Package db opens PostgreSQL and applies embedded migrations.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// IsUniqueViolation reports whether err is a PostgreSQL unique-constraint
// violation (SQLSTATE 23505).
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return strings.Contains(strings.ToLower(err.Error()), "sqlstate 23505")
}

// IsForeignKeyViolation reports whether err is a PostgreSQL foreign-key
// constraint violation (SQLSTATE 23503).
func IsForeignKeyViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23503"
	}
	return strings.Contains(strings.ToLower(err.Error()), "sqlstate 23503")
}

// Open opens the PostgreSQL database for a DSN using the placeholder-rewriting
// pgx driver. SQLite paths are rejected.
func Open(dsn string) (*sql.DB, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	if !isPostgresDSN(dsn) {
		return nil, fmt.Errorf("database DSN must be postgres:// or postgresql://; SQLite is no longer supported")
	}
	return openPostgres(dsn)
}

// openPostgres opens a PostgreSQL pool through the pgx wrapper driver.
func openPostgres(dsn string) (*sql.DB, error) {
	if _, err := pgPlaceholder(); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open(pgPlaceholderDriverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(4)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return sqlDB, nil
}

// Migrate applies the embedded PostgreSQL migrations.
func Migrate(ctx context.Context, sqlDB *sql.DB) error {
	return migratePostgres(ctx, sqlDB)
}

func migrationVersion(name string) (int, error) {
	base := strings.SplitN(name, "_", 2)[0]
	v, err := strconv.Atoi(base)
	if err != nil {
		return 0, fmt.Errorf("invalid migration name %q", name)
	}
	return v, nil
}
