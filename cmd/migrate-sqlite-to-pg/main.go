// Command migrate-sqlite-to-pg copies the legacy SQLite database into
// PostgreSQL. It never logs or echoes the target DSN.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db/migrate_tool"
)

func main() {
	var (
		sqlitePath  string
		postgresDSN string
		truncate    bool
		batch       int
	)
	flag.StringVar(&sqlitePath, "sqlite", "", "path to the source SQLite snapshot (opened read-only)")
	flag.StringVar(&postgresDSN, "postgres", "", "target PostgreSQL DSN (never printed)")
	flag.BoolVar(&truncate, "truncate", false, "truncate the target tables before copying")
	flag.IntVar(&batch, "batch", migrate_tool.DefaultBatchSize, "rows per INSERT batch")
	flag.Parse()

	if sqlitePath == "" || postgresDSN == "" {
		fmt.Fprintln(os.Stderr, "both -sqlite and -postgres are required")
		flag.Usage()
		os.Exit(2)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	counts, err := migrate_tool.Run(ctx, sqlitePath, postgresDSN, migrate_tool.Options{
		Truncate:  truncate,
		BatchSize: batch,
		Logger:    logger,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "migration failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("%-22s %10s\n", "table", "rows")
	var total int64
	for _, count := range counts {
		fmt.Printf("%-22s %10d\n", count.Table, count.Rows)
		total += count.Rows
	}
	fmt.Printf("%-22s %10d\n", "TOTAL", total)
	fmt.Println("migration completed and row counts verified")
}
