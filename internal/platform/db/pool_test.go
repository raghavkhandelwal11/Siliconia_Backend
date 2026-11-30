package db

import "testing"

func TestPoolSizeComesFromURLOrDefault(t *testing.T) {
	for url, want := range map[string]int32{
		"postgres://u:p@h:5432/d?sslmode=disable":                   DefaultMaxConns,
		"postgres://u:p@h:5432/d?sslmode=disable&pool_max_conns=10": 10,
	} {
		cfg, err := poolConfig(url)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaxConns != want {
			t.Errorf("%s: MaxConns = %d, want %d", url, cfg.MaxConns, want)
		}
	}
}
