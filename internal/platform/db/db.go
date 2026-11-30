// Package db opens the PostgreSQL pool and runs transactions (LLD 4.4).
package db

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultMaxConns is the pool size when DATABASE_MAX_CONNS is not set.
const DefaultMaxConns = 20

// Open connects to PostgreSQL and checks the connection. DATABASE_MAX_CONNS
// sets the pool size (the lite server uses 10 so the API and the worker stay
// within Postgres's 40 connections); otherwise it is 20. It is a separate
// setting, not a DATABASE_URL parameter: the migration tool passes unknown URL
// parameters to the server, which refuses them.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := poolConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConnIdleTime = 5 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: connect: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: ping: %w", err)
	}
	return pool, nil
}

func poolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: parse url: %w", err)
	}
	cfg.MaxConns = DefaultMaxConns
	if v := os.Getenv("DATABASE_MAX_CONNS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 2 || n > 200 {
			return nil, fmt.Errorf("db: DATABASE_MAX_CONNS must be a number from 2 to 200, got %q", v)
		}
		cfg.MaxConns = int32(n)
	}
	return cfg, nil
}

// InTx runs fn in one transaction, committing on success and rolling back on
// error or panic. Business writes and their outbox events share this
// transaction so they commit together.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) (err error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
