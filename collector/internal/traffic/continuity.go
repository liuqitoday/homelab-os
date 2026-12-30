package traffic

import (
	"context"
	"database/sql"
)

// Only live counters have a rolling baseline. Keep track of vanished keys
// in the same transaction; a returning monthly counter is not new traffic.
func changedDevices(ctx context.Context, reader queryer, tx *sql.Tx, prev, cur map[string]raw) (map[string]bool, error) {
	invalid := make(map[string]bool)
	rows, err := reader.QueryContext(ctx, "SELECT row_key FROM missing_counters")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var returned []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if r, ok := cur[key]; ok {
			invalid[r.deviceID()] = true
			returned = append(returned, key)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, key := range returned {
		if _, err := tx.ExecContext(ctx, "DELETE FROM missing_counters WHERE row_key=?", key); err != nil {
			return nil, err
		}
	}
	for key, old := range prev {
		r, ok := cur[key]
		if !ok {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO missing_counters VALUES(?)", key); err != nil {
				return nil, err
			}
		}
		if !ok || r.tx < old.tx || r.rx < old.rx || r.conns < old.conns {
			invalid[old.deviceID()] = true
		}
	}
	return invalid, nil
}

// A reset cannot be masked by growth on a different port of the same device.
// Unaffected devices can still open new ports. Returning keys are already
// quarantined by changedDevices, including across collector restarts.
func liveDifference(prev, cur map[string]raw, invalid map[string]bool) ([]raw, string) {
	if len(invalid) != 0 {
		for key, r := range prev {
			if invalid[r.deviceID()] {
				delete(prev, key)
			}
		}
		for key, r := range cur {
			if invalid[r.deviceID()] {
				delete(cur, key)
			}
		}
	}
	rows, state := difference(prev, cur)
	if len(invalid) != 0 {
		if len(rows) == 0 {
			return nil, "reset"
		}
		return rows, "incomplete"
	}
	if state == "day" {
		state = "sample"
	}
	return rows, state
}
