//go:build !oneconn

package store

// Each connection has its own SQLite page cache. Keep the pool warm between bursts.
const maxConns = 16
