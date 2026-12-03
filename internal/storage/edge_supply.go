package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SupplyChange is one power mode the IoT2050 took (SUPPLY_MODE_CHANGED):
// grid, blackout, island, generator, transition, unknown.
type SupplyChange struct {
	Time time.Time
	From string
	To   string
}

// SupplyChanges are the power modes a site's IoT2050 took in [from, to),
// oldest first, at most limit of them.
func SupplyChanges(ctx context.Context, pool *pgxpool.Pool, siteID string, from, to time.Time, limit int) ([]SupplyChange, error) {
	rows, err := pool.Query(ctx, `
		SELECT time, COALESCE(context->>'from', ''), COALESCE(context->>'to', '')
		FROM edge_events
		WHERE site_id = $1 AND code = 'SUPPLY_MODE_CHANGED' AND time >= $2 AND time < $3
		ORDER BY time ASC LIMIT $4`, siteID, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SupplyChange
	for rows.Next() {
		var c SupplyChange
		if err := rows.Scan(&c.Time, &c.From, &c.To); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
