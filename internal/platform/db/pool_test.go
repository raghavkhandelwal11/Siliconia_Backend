package db

import "testing"

const testURL = "postgres://u:p@h:5432/d?sslmode=disable"

func TestPoolSizeFromSettingOrDefault(t *testing.T) {
	cfg, err := poolConfig(testURL)
	if err != nil || cfg.MaxConns != DefaultMaxConns {
		t.Fatalf("default: %v %v", cfg.MaxConns, err)
	}
	t.Setenv("DATABASE_MAX_CONNS", "10")
	if cfg, err = poolConfig(testURL); err != nil || cfg.MaxConns != 10 {
		t.Fatalf("setting: %v %v", cfg.MaxConns, err)
	}
	t.Setenv("DATABASE_MAX_CONNS", "lots")
	if _, err = poolConfig(testURL); err == nil {
		t.Fatal("a bad value must be refused at start-up")
	}
}
