package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"

	pgxstdlib "github.com/jackc/pgx/v5/stdlib"
)

// SQL dialects returned by Dialect.
const (
	DialectSQLite   = "sqlite"
	DialectPostgres = "postgres"
)

// pgPlaceholderDriverName is the database/sql driver name registered for the
// placeholder-rewriting PostgreSQL driver.
const pgPlaceholderDriverName = "pgx-placeholder"

var (
	registerPGOnce sync.Once
	registerPGErr  error
	pgDriver       *placeholderDriver
)

// isPostgresDSN reports whether the DSN targets PostgreSQL.
func isPostgresDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

// pgPlaceholder returns the registered wrapper driver, registering it on first
// use. Registration can only happen once per process, so it is guarded.
func pgPlaceholder() (driver.Driver, error) {
	registerPGOnce.Do(func() {
		inner := pgxstdlib.GetDefaultDriver()
		if inner == nil {
			registerPGErr = errors.New("db: pgx default driver is unavailable")
			return
		}
		pgDriver = &placeholderDriver{inner: inner}
		sql.Register(pgPlaceholderDriverName, pgDriver)
	})
	return pgDriver, registerPGErr
}

// Dialect reports the SQL dialect behind the connection pool.
func Dialect(sqlDB *sql.DB) string {
	if sqlDB != nil {
		if _, ok := sqlDB.Driver().(*placeholderDriver); ok {
			return DialectPostgres
		}
	}
	return DialectSQLite
}

// placeholderDriver wraps the pgx database/sql driver. Connections expose only
// Prepare, so database/sql always rewrites '?' placeholders to '$n' before a
// statement reaches PostgreSQL (pgx's own Execer/Queryer shortcuts are hidden).
type placeholderDriver struct {
	inner driver.Driver
}

func (d *placeholderDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return &placeholderConn{inner: conn}, nil
}

type placeholderConn struct {
	inner driver.Conn
}

func (c *placeholderConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *placeholderConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	rewritten, err := RewritePlaceholders(query)
	if err != nil {
		return nil, err
	}
	if preparer, ok := c.inner.(driver.ConnPrepareContext); ok {
		return preparer.PrepareContext(ctx, rewritten)
	}
	return c.inner.Prepare(rewritten)
}

func (c *placeholderConn) Close() error { return c.inner.Close() }

func (c *placeholderConn) Begin() (driver.Tx, error) { return c.inner.Begin() }

func (c *placeholderConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if beginner, ok := c.inner.(driver.ConnBeginTx); ok {
		return beginner.BeginTx(ctx, opts)
	}
	return c.inner.Begin()
}

func (c *placeholderConn) Ping(ctx context.Context) error {
	if pinger, ok := c.inner.(driver.Pinger); ok {
		return pinger.Ping(ctx)
	}
	return nil
}

// CheckNamedValue delegates type conversion to pgx when it supports it.
func (c *placeholderConn) CheckNamedValue(nv *driver.NamedValue) error {
	if checker, ok := c.inner.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

// RewritePlaceholders converts database/sql '?' placeholders into PostgreSQL
// '$n' placeholders. Question marks inside single-quoted strings, quoted
// identifiers, line/block comments and dollar-quoted strings are left alone.
// An unterminated construct is reported as an error instead of silently
// producing broken SQL.
func RewritePlaceholders(query string) (string, error) {
	if !strings.ContainsRune(query, '?') {
		// Still validate the quoting so a broken statement fails consistently.
		if _, err := skipSQLConstructsOnly(query); err != nil {
			return "", err
		}
		return query, nil
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	for i := 0; i < len(query); {
		end, ok, err := skipSQLConstruct(query, i)
		if err != nil {
			return "", err
		}
		if ok {
			b.WriteString(query[i:end])
			i = end
			continue
		}
		if query[i] == '$' {
			// Keep positional parameters that are already $n and continue the
			// numbering after them, so mixed input never collides.
			if end, num, isParam := readPositionalParam(query, i); isParam {
				if num > n {
					n = num
				}
				b.WriteString(query[i:end])
				i = end
				continue
			}
		}
		if query[i] == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(fmt.Sprintf("%d", n))
			i++
			continue
		}
		b.WriteByte(query[i])
		i++
	}
	return b.String(), nil
}

// skipSQLConstructsOnly validates quoting without rewriting anything.
func skipSQLConstructsOnly(query string) (struct{}, error) {
	for i := 0; i < len(query); {
		end, ok, err := skipSQLConstruct(query, i)
		if err != nil {
			return struct{}{}, err
		}
		if ok {
			i = end
			continue
		}
		i++
	}
	return struct{}{}, nil
}

// skipSQLConstruct returns the index just past a quoted string, quoted
// identifier, comment or dollar-quoted string starting at i. ok is false when
// sql[i] starts none of them.
func skipSQLConstruct(sql string, i int) (end int, ok bool, err error) {
	if i >= len(sql) {
		return i, false, nil
	}
	switch sql[i] {
	case '-':
		if i+1 < len(sql) && sql[i+1] == '-' {
			j := strings.IndexByte(sql[i+2:], '\n')
			if j < 0 {
				return len(sql), true, nil
			}
			return i + 2 + j, true, nil
		}
	case '/':
		if i+1 < len(sql) && sql[i+1] == '*' {
			j := strings.Index(sql[i+2:], "*/")
			if j < 0 {
				return 0, false, fmt.Errorf("unterminated block comment")
			}
			return i + 2 + j + 2, true, nil
		}
	case '\'':
		return skipQuoted(sql, i, '\'', "string")
	case '"':
		return skipQuoted(sql, i, '"', "quoted identifier")
	case '$':
		return skipDollarQuote(sql, i)
	}
	return i, false, nil
}

// skipQuoted scans a delimiter-quoted token where the delimiter is escaped by
// doubling it (” inside strings, "" inside identifiers).
func skipQuoted(sql string, start int, delim byte, kind string) (int, bool, error) {
	for i := start + 1; i < len(sql); i++ {
		if sql[i] != delim {
			continue
		}
		if i+1 < len(sql) && sql[i+1] == delim {
			i++ // doubled delimiter is an escaped one
			continue
		}
		return i + 1, true, nil
	}
	return 0, false, fmt.Errorf("unterminated %s", kind)
}

// skipDollarQuote scans a PostgreSQL dollar-quoted string ($tag$...$tag$).
// $1-style positional parameters are not dollar quotes.
func skipDollarQuote(sql string, start int) (int, bool, error) {
	j := start + 1
	for j < len(sql) && isDollarTagChar(sql[j]) {
		j++
	}
	if j >= len(sql) || sql[j] != '$' {
		return start, false, nil
	}
	tag := sql[start+1 : j]
	if tag != "" && sql[start+1] >= '0' && sql[start+1] <= '9' {
		// "$1" or similar: a positional parameter, not a dollar quote.
		return start, false, nil
	}
	delim := sql[start : j+1]
	closeIdx := strings.Index(sql[j+1:], delim)
	if closeIdx < 0 {
		return 0, false, fmt.Errorf("unterminated dollar-quoted string")
	}
	return j + 1 + closeIdx + len(delim), true, nil
}

// readPositionalParam parses a PostgreSQL $n positional parameter at i.
func readPositionalParam(sql string, i int) (end int, num int, ok bool) {
	if i >= len(sql) || sql[i] != '$' || i+1 >= len(sql) || sql[i+1] < '0' || sql[i+1] > '9' {
		return i, 0, false
	}
	j := i + 1
	value := 0
	for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
		value = value*10 + int(sql[j]-'0')
		j++
	}
	return j, value, true
}

func isDollarTagChar(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// splitSQLStatements splits a PostgreSQL script on top-level semicolons,
// ignoring semicolons inside strings, identifiers, comments and dollar-quoted
// bodies. Chunks that contain only whitespace/comments are dropped.
func splitSQLStatements(script string) ([]string, error) {
	var out []string
	start := 0
	for i := 0; i < len(script); {
		end, ok, err := skipSQLConstruct(script, i)
		if err != nil {
			return nil, err
		}
		if ok {
			i = end
			continue
		}
		if script[i] == ';' {
			if stmt := strings.TrimSpace(script[start:i]); hasSQLContent(stmt) {
				out = append(out, stmt)
			}
			start = i + 1
		}
		i++
	}
	if stmt := strings.TrimSpace(script[start:]); hasSQLContent(stmt) {
		out = append(out, stmt)
	}
	return out, nil
}

// hasSQLContent reports whether a chunk has anything besides whitespace and
// comments. It is used to drop empty trailing chunks.
func hasSQLContent(chunk string) bool {
	for i := 0; i < len(chunk); {
		if chunk[i] == '-' && i+1 < len(chunk) && chunk[i+1] == '-' {
			if j := strings.IndexByte(chunk[i+2:], '\n'); j < 0 {
				return false
			} else {
				i += 2 + j
				continue
			}
		}
		if chunk[i] == '/' && i+1 < len(chunk) && chunk[i+1] == '*' {
			if j := strings.Index(chunk[i+2:], "*/"); j < 0 {
				return false
			} else {
				i += 2 + j + 2
				continue
			}
		}
		if !unicode.IsSpace(rune(chunk[i])) {
			return true
		}
		i++
	}
	return false
}
