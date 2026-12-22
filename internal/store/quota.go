package store

import (
	"context"
	"time"
)

// QuotaUsage holds the tokens consumed on this executor in one minute bucket by one source and model.
type QuotaUsage struct {
	At                          int64
	Terminal, Via, Agent, Model string
	Tokens                      int64
}

// QuotaUsageBetween groups one bounded read into 1-minute buckets aligned to start so exact
// ResetsAt - span window boundaries never bleed pre-reset usage from earlier in the same hour.
func (s *Store) QuotaUsageBetween(ctx context.Context, start, end int64) ([]QuotaUsage, error) {
	step := time.Minute.Milliseconds()
	rows, err := s.db.QueryContext(ctx, `SELECT (at - ?) / ? AS bucket, terminal, via, agent, model,
		SUM(input + output + cache_read + cache_write) FROM usage
		WHERE at >= ? AND at <= ? AND IFNULL(machine, '') = ''
		GROUP BY bucket, terminal, via, agent, model`, start, step, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QuotaUsage
	for rows.Next() {
		var bucket int64
		var r QuotaUsage
		if err := rows.Scan(&bucket, &r.Terminal, &r.Via, &r.Agent, &r.Model, &r.Tokens); err != nil {
			return nil, err
		}
		r.At = start + bucket*step
		out = append(out, r)
	}
	return out, rows.Err()
}
