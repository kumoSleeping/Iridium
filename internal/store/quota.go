package store

import (
	"context"
	"time"
)

// QuotaUsage holds the tokens consumed on this executor in one hour by one source and model.
type QuotaUsage struct {
	At                          int64
	Terminal, Via, Agent, Model string
	Tokens                      int64
}

// QuotaUsageBetween groups one bounded read into hours aligned to the first bucket in the viewer's
// time zone. Both hourly and daily quota windows can then use it without rounding a bucket twice.
func (s *Store) QuotaUsageBetween(ctx context.Context, start, end int64) ([]QuotaUsage, error) {
	hour := time.Hour.Milliseconds()
	rows, err := s.db.QueryContext(ctx, `SELECT (at - ?) / ? AS bucket, terminal, via, agent, model,
		SUM(input + output + cache_read + cache_write) FROM usage
		WHERE at >= ? AND at <= ? AND IFNULL(machine, '') = ''
		GROUP BY bucket, terminal, via, agent, model`, start, hour, start, end)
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
		r.At = start + bucket*hour
		out = append(out, r)
	}
	return out, rows.Err()
}
