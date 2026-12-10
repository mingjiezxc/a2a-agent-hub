package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPlaceholderRewrite(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{
			name: "no placeholders",
			in:   "SELECT 1",
			want: "SELECT 1",
		},
		{
			name: "single placeholder",
			in:   "SELECT * FROM users WHERE id = ?",
			want: "SELECT * FROM users WHERE id = $1",
		},
		{
			name: "multiple placeholders are numbered in order",
			in:   "UPDATE t SET a = ?, b = ? WHERE id = ? AND owner = ?",
			want: "UPDATE t SET a = $1, b = $2 WHERE id = $3 AND owner = $4",
		},
		{
			name: "question marks in single-quoted strings are kept",
			in:   "SELECT '?', ? FROM t WHERE name = 'what?'",
			want: "SELECT '?', $1 FROM t WHERE name = 'what?'",
		},
		{
			name: "doubled single quotes escape",
			in:   "SELECT 'it''s ?', ?",
			want: "SELECT 'it''s ?', $1",
		},
		{
			name: "question marks in quoted identifiers are kept",
			in:   `SELECT "we?ird", ? FROM t`,
			want: `SELECT "we?ird", $1 FROM t`,
		},
		{
			name: "line comments are skipped",
			in:   "SELECT ? -- why? because\n, ?",
			want: "SELECT $1 -- why? because\n, $2",
		},
		{
			name: "block comments are skipped",
			in:   "SELECT ? /* what? */, ?",
			want: "SELECT $1 /* what? */, $2",
		},
		{
			name: "dollar-quoted bodies are skipped",
			in:   "SELECT $$?$$, ?",
			want: "SELECT $$?$$, $1",
		},
		{
			name: "tagged dollar quote with comment markers",
			in:   "SELECT $q$ -- not a comment ? $q$, ?",
			want: "SELECT $q$ -- not a comment ? $q$, $1",
		},
		{
			name: "existing positional parameters are kept",
			in:   "SELECT $1, ?",
			want: "SELECT $1, $2",
		},
		{
			name: "question mark inside a dollar tag is not a quote",
			in:   "SELECT $tag$?$tag$, ?",
			want: "SELECT $tag$?$tag$, $1",
		},
		{
			name:    "unterminated string",
			in:      "SELECT 'abc ?",
			wantErr: true,
		},
		{
			name:    "unterminated quoted identifier",
			in:      `SELECT "abc ?`,
			wantErr: true,
		},
		{
			name:    "unterminated block comment",
			in:      "SELECT /* ?",
			wantErr: true,
		},
		{
			name:    "unterminated dollar quote",
			in:      "SELECT $tag$ ?",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RewritePlaceholders(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("RewritePlaceholders(%q) = %q, want an error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("RewritePlaceholders(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("RewritePlaceholders(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSplitSQLStatements(t *testing.T) {
	script := `-- header comment
CREATE TABLE a (id TEXT); -- trailing? comment with ; inside
INSERT INTO a VALUES ('x;y');
/* block ; comment */ CREATE INDEX idx_a ON a(id);
SELECT $body$;not a split;$body$;
`
	statements, err := splitSQLStatements(script)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if len(statements) != 4 {
		t.Fatalf("statements = %d (%q), want 4", len(statements), statements)
	}
	if !strings.Contains(statements[0], "CREATE TABLE a") {
		t.Fatalf("statement 0 = %q", statements[0])
	}
	if !strings.Contains(statements[1], "INSERT INTO a VALUES ('x;y')") {
		t.Fatalf("statement 1 = %q", statements[1])
	}
	if !strings.Contains(statements[2], "CREATE INDEX idx_a") {
		t.Fatalf("statement 2 = %q", statements[2])
	}
	if !strings.Contains(statements[3], "$body$;not a split;$body$") {
		t.Fatalf("statement 3 = %q", statements[3])
	}

	if got, err := splitSQLStatements("  \n\t "); err != nil || len(got) != 0 {
		t.Fatalf("whitespace script = %v, %v", got, err)
	}
	if got, err := splitSQLStatements("-- only a comment\n"); err != nil || len(got) != 0 {
		t.Fatalf("comment-only script = %v, %v", got, err)
	}
	if _, err := splitSQLStatements("SELECT 'unterminated"); err == nil {
		t.Fatal("unterminated string must fail the split")
	}
}

func TestDialectSQLite(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "dialect.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if got := Dialect(sqlDB); got != DialectSQLite {
		t.Fatalf("Dialect = %q, want %q", got, DialectSQLite)
	}
}
