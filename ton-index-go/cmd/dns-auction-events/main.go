package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	keyPrefix        = "ton-index:v1"
	defaultBatchSize = 100
	defaultPause     = 200 * time.Millisecond
)

func openPG(ctx context.Context, dsn string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse -pg: %w", err)
	}
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["statement_timeout"] = "60s"
	cfg.RuntimeParams["jit"] = "off"
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	return pgx.ConnectConfig(ctx, cfg)
}

func main() {
	var pgDsn, kvrocksAddr, kvrocksPassword, outPath string
	var batchSize int
	var pause time.Duration
	var dryRun bool

	flag.StringVar(&pgDsn, "pg", "postgresql://localhost:5432", "PostgreSQL connection string with full transaction history")
	flag.StringVar(&kvrocksAddr, "kvrocks", "", "Kvrocks master address")
	flag.StringVar(&kvrocksPassword, "kvrocks-password", "", "Kvrocks password")
	flag.BoolVar(&dryRun, "dry-run", false, "Replay history without writing to Kvrocks")
	flag.StringVar(&outPath, "out", "", "Optional path to write replayed event records as JSON lines")
	flag.IntVar(&batchSize, "batch-size", defaultBatchSize, "Items per Postgres query and records per Kvrocks write batch")
	flag.DurationVar(&pause, "pause", defaultPause, "Pause between batches")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: dns-auction-events [flags]\n\nBackfill .ton DNS auction event records from PostgreSQL transaction history into Kvrocks.")
		flag.PrintDefaults()
	}
	flag.Parse()

	if kvrocksAddr == "" {
		log.Fatal("-kvrocks is required")
	}
	if batchSize < 1 {
		log.Fatal("-batch-size must be >= 1")
	}
	if pause < 0 {
		log.Fatal("-pause must be >= 0")
	}

	log.Printf("start: kvrocks=%s dry_run=%v batch_size=%d pause=%s", kvrocksAddr, dryRun, batchSize, pause)

	ctx := context.Background()
	client := redis.NewClient(&redis.Options{
		Addr:        kvrocksAddr,
		Password:    kvrocksPassword,
		ReadTimeout: 30 * time.Second,
	})
	defer client.Close()

	var dst redis.UniversalClient
	if !dryRun {
		dst = client
	}
	if err := run(ctx, client, dst, pgDsn, outPath, batchSize, pause); err != nil {
		log.Fatal(err)
	}
}
