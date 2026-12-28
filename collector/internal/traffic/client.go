package traffic

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"strings"
	"time"
)

var ErrNoClientSamples = errors.New("no persisted client samples in window")

// ClientThroughputPoint is one measured client interval. Rates come only from
// byte deltas between consecutive nlbwmon captures; they are not inferred from
// the client's instantaneous link rate or from WAN totals.
type ClientThroughputPoint struct {
	DurationSec int64   `json:"durationSec"`
	TS          int64   `json:"ts"`
	Label       string  `json:"label"`
	DownMbps    float64 `json:"downMbps"`
	UpMbps      float64 `json:"upMbps"`
	DownBytes   uint64  `json:"downBytes"`
	UpBytes     uint64  `json:"upBytes"`
	Conns       uint64  `json:"conns"`
}

type ClientThroughput struct {
	OK               bool                    `json:"ok"`
	Window           string                  `json:"window"`
	StepSec          int                     `json:"stepSec"`
	RetentionDays    int                     `json:"retentionDays"`
	ClientKey        string                  `json:"clientKey,omitempty"`
	MAC              string                  `json:"mac,omitempty"`
	IP               string                  `json:"ip,omitempty"`
	TotalDownBytes   uint64                  `json:"totalDownBytes"`
	TotalUpBytes     uint64                  `json:"totalUpBytes"`
	PeakDownMbps     float64                 `json:"peakDownMbps"`
	PeakUpMbps       float64                 `json:"peakUpMbps"`
	ProxyAttribution bool                    `json:"proxyAttribution"`
	Points           []ClientThroughputPoint `json:"points"`
}

func clientWindow(raw string) (string, time.Duration, bool) {
	switch raw {
	case "", "1h":
		return "1h", time.Hour, true
	case "6h":
		return "6h", 6 * time.Hour, true
	case "24h":
		return "24h", 24 * time.Hour, true
	default:
		return "", 0, false
	}
}

func validClientMAC(value string) string {
	value = strings.TrimSpace(value)
	hw, err := net.ParseMAC(value)
	if err != nil || len(hw) != 6 {
		return ""
	}
	return strings.ToUpper(hw.String())
}

// ReadClientThroughput reads persisted usage rows for one identity. Longer
// windows are intentionally unavailable until hourly rollups preserve timing
// and peak calculations without inventing them from daily totals.
func ReadClientThroughput(ctx context.Context, db *sql.DB, mac, ip, window string, now time.Time) (ClientThroughput, error) {
	label, duration, ok := clientWindow(window)
	out := ClientThroughput{
		OK:               true,
		Window:           label,
		RetentionDays:    90,
		ProxyAttribution: false,
		Points:           []ClientThroughputPoint{},
	}
	if !ok {
		return out, ErrRange
	}
	out.MAC = validClientMAC(mac)
	out.IP = strings.TrimSpace(ip)
	out.ClientKey = out.MAC
	if out.MAC == "" {
		if strings.TrimSpace(mac) != "" || net.ParseIP(out.IP) == nil {
			return out, ErrRange
		}
		out.ClientKey = out.IP
	}
	to := now.Unix()
	from := to - int64(duration/time.Second)
	// A client identified by MAC keeps its own history across DHCP changes.
	// Use the address only for requests that have no hardware identifier.
	selector, identity := "u.mac = ? COLLATE NOCASE", out.MAC
	if out.MAC == "" {
		selector, identity = "EXISTS (SELECT 1 FROM json_each(u.ips) WHERE value = ?)", out.IP
	}
	rows, err := db.QueryContext(ctx, `
		SELECT s.stamp, s.start, SUM(u.tx), SUM(u.rx), SUM(u.conns)
		FROM samples s JOIN usage u USING(stamp)
		WHERE s.stamp>? AND s.stamp<=? AND s.kind IN ('sample','incomplete') AND s.start>=?
		AND `+selector+`
		GROUP BY s.stamp, s.start ORDER BY s.stamp`, from, to, from, identity)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var stamp, start int64
		var up, down, conns uint64
		if err := rows.Scan(&stamp, &start, &up, &down, &conns); err != nil {
			return out, err
		}
		elapsed := stamp - start
		if elapsed <= 0 || elapsed > int64(maxInterval/time.Second) {
			continue
		}
		// A zero step denotes a mixed cadence. Each point has its own duration.
		if len(out.Points) == 0 {
			out.StepSec = int(elapsed)
		} else if out.StepSec != int(elapsed) {
			out.StepSec = 0
		}
		downMbps := roundRate(float64(down) * 8 / 1_000_000 / float64(elapsed))
		upMbps := roundRate(float64(up) * 8 / 1_000_000 / float64(elapsed))
		point := ClientThroughputPoint{
			DurationSec: elapsed,
			TS:          stamp * 1000, Label: time.Unix(stamp, 0).In(Beijing).Format("15:04"),
			DownMbps: downMbps, UpMbps: upMbps,
			DownBytes: down, UpBytes: up, Conns: conns,
		}
		out.Points = append(out.Points, point)
		out.TotalDownBytes += down
		out.TotalUpBytes += up
		out.PeakDownMbps = max(out.PeakDownMbps, downMbps)
		out.PeakUpMbps = max(out.PeakUpMbps, upMbps)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(out.Points) == 0 {
		return out, ErrNoClientSamples
	}
	return out, nil
}

func roundRate(value float64) float64 {
	return float64(int64(value*100+0.5)) / 100
}
