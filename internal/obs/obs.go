// Package obs implements log and metric storage/retrieval for Sites.
// Log lines and metric samples are stored in SQLite and streamed via the API.
package obs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/id"
)

// LogLine is a single log line from a site container.
type LogLine struct {
	ID        string
	SiteID    string
	Container string
	At        time.Time
	Stream    string // stdout | stderr
	Line      string
}

// Incident is a crash or health snapshot for a Site container, reported by
// the agent and exposed through GET /v1/sites/{siteId}/incidents.
type Incident struct {
	ID           string
	SiteID       string
	NodeID       string
	Container    string
	Kind         string // crash | oom | unhealthy | restart_loop
	ExitCode     *int
	OomKilled    bool
	RestartCount int
	LastLogs     []string
	LastStats    []map[string]any
	At           time.Time
}

// StatsSample is a single stats sample from a site container.
type StatsSample struct {
	ID        string
	SiteID    string
	Container string
	At        time.Time
	CPUMilli  int64
	MemBytes  int64
	NetRx     int64
	NetTx     int64
	BlkR      int64
	BlkW      int64
}

// Store is the persistence port for logs and metrics.
type Store interface {
	InsertLogLines(ctx context.Context, lines []LogLine) error
	StreamLogs(ctx context.Context, siteID, container string, follow bool, tail int, since time.Time, q string) (<-chan LogLine, error)
	InsertStatsSample(ctx context.Context, s StatsSample) error
	StreamStats(ctx context.Context, siteID, container string, since time.Time) (<-chan StatsSample, error)
	// ListIncidents returns crash snapshots for a Site, newest first.
	ListIncidents(ctx context.Context, siteID string, limit int, cursor string) ([]Incident, error)
}

// DBStore implements Store over *sql.DB.
type DBStore struct{ db *sql.DB }

func NewDBStore(db *sql.DB) *DBStore { return &DBStore{db: db} }

func (s *DBStore) InsertLogLines(ctx context.Context, lines []LogLine) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, l := range lines {
		if l.ID == "" {
			l.ID = id.New()
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO log_lines (site_id, container, at, stream, line)
			 VALUES (?, ?, ?, ?, ?)`,
			l.SiteID, l.Container, l.At.UTC().UnixNano(), l.Stream, l.Line)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *DBStore) StreamLogs(ctx context.Context, siteID, container string, follow bool, tail int, since time.Time, q string) (<-chan LogLine, error) {
	where := []string{"site_id = ?"}
	args := []any{siteID}
	if container != "" {
		where = append(where, "container = ?")
		args = append(args, container)
	}
	if !since.IsZero() {
		where = append(where, "at > ?")
		args = append(args, since.UnixNano())
	}
	if q != "" {
		where = append(where, "line LIKE ?")
		args = append(args, "%"+q+"%")
	}
	where = append(where, "ORDER BY at DESC")
	if tail > 0 {
		where = append(where, "LIMIT ?")
		args = append(args, tail)
	}
	qstr := `SELECT id, site_id, container, at, stream, line FROM log_lines WHERE ` + joinWhere(where)
	rows, err := s.db.QueryContext(ctx, qstr, args...)
	if err != nil {
		return nil, err
	}
	out := make(chan LogLine, 128)
	go func() {
		defer close(out)
		defer rows.Close()
		var seen map[string]bool
		if follow {
			seen = make(map[string]bool)
		}
		for rows.Next() {
			var l LogLine
			var atNano int64
			if err := rows.Scan(&l.ID, &l.SiteID, &l.Container, &atNano, &l.Stream, &l.Line); err != nil {
				return
			}
			l.At = time.Unix(0, atNano).UTC()
			if follow {
				if seen[l.ID] {
					continue
				}
				seen[l.ID] = true
			}
			select {
			case out <- l:
			case <-ctx.Done():
				return
			}
		}
		if follow {
			s.followLogs(ctx, siteID, container, since, q, out, seen)
		}
	}()
	return out, nil
}

func (s *DBStore) followLogs(ctx context.Context, siteID, container string, since time.Time, q string, out chan<- LogLine, seen map[string]bool) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	lastAt := since
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			where := []string{"site_id = ?", "at > ?"}
			args := []any{siteID, lastAt.UnixNano()}
			if container != "" {
				where = append(where, "container = ?")
				args = append(args, container)
			}
			if q != "" {
				where = append(where, "line LIKE ?")
				args = append(args, "%"+q+"%")
			}
			where = append(where, "ORDER BY at ASC")
			rows, err := s.db.QueryContext(ctx,
				`SELECT id, site_id, container, at, stream, line FROM log_lines WHERE `+joinWhere(where), args...)
			if err != nil {
				continue
			}
			for rows.Next() {
				var l LogLine
				var atNano int64
				if err := rows.Scan(&l.ID, &l.SiteID, &l.Container, &atNano, &l.Stream, &l.Line); err != nil {
					rows.Close()
					continue
				}
				l.At = time.Unix(0, atNano).UTC()
				if seen[l.ID] {
					continue
				}
				seen[l.ID] = true
				lastAt = l.At
				select {
				case out <- l:
				case <-ctx.Done():
					rows.Close()
					return
				}
			}
			rows.Close()
		}
	}
}

func (s *DBStore) InsertStatsSample(ctx context.Context, sample StatsSample) error {
	if sample.ID == "" {
		sample.ID = id.New()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO metric_samples (site_id, container, at, cpu_milli, mem_bytes, net_rx, net_tx, blk_r, blk_w)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sample.SiteID, sample.Container, sample.At.UTC().Unix(), sample.CPUMilli, sample.MemBytes, sample.NetRx, sample.NetTx, sample.BlkR, sample.BlkW)
	return err
}

func (s *DBStore) StreamStats(ctx context.Context, siteID, container string, since time.Time) (<-chan StatsSample, error) {
	where := []string{"site_id = ?"}
	args := []any{siteID}
	if container != "" {
		where = append(where, "container = ?")
		args = append(args, container)
	}
	if !since.IsZero() {
		where = append(where, "at > ?")
		args = append(args, since.Unix())
	}
	where = append(where, "ORDER BY at DESC")
	args = append(args, 100)
	qstr := `SELECT id, site_id, container, at, cpu_milli, mem_bytes, net_rx, net_tx, blk_r, blk_w FROM metric_samples WHERE ` + joinWhere(where)
	rows, err := s.db.QueryContext(ctx, qstr, args...)
	if err != nil {
		return nil, err
	}
	out := make(chan StatsSample, 128)
	go func() {
		defer close(out)
		defer rows.Close()
		for rows.Next() {
			var sample StatsSample
			var atSec int64
			if err := rows.Scan(&sample.ID, &sample.SiteID, &sample.Container, &atSec, &sample.CPUMilli, &sample.MemBytes, &sample.NetRx, &sample.NetTx, &sample.BlkR, &sample.BlkW); err != nil {
				return
			}
			sample.At = time.Unix(atSec, 0).UTC()
			select {
			case out <- sample:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (s *DBStore) ListIncidents(ctx context.Context, siteID string, limit int, cursor string) ([]Incident, error) {
	where := []string{"site_id = ?"}
	args := []any{siteID}
	if cursor != "" {
		where = append(where, "at < ?")
		args = append(args, cursor)
	}
	args = append(args, limit)
	q := `SELECT id, site_id, node_id, container, kind, exit_code, oom_killed, restart_count,
		last_logs, last_stats, at FROM incidents WHERE ` + joinWhere(where) + ` ORDER BY at DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Incident
	for rows.Next() {
		var inc Incident
		var (
			exitCode   sql.NullInt64
			oomKilled  int
			restartCnt int
			lastLogs   sql.NullString
			lastStats  sql.NullString
			at         string
		)
		if err := rows.Scan(&inc.ID, &inc.SiteID, &inc.NodeID, &inc.Container, &inc.Kind,
			&exitCode, &oomKilled, &restartCnt, &lastLogs, &lastStats, &at); err != nil {
			return nil, err
		}
		if exitCode.Valid {
			v := int(exitCode.Int64)
			inc.ExitCode = &v
		}
		inc.OomKilled = oomKilled != 0
		inc.RestartCount = restartCnt
		if lastLogs.Valid {
			if err := json.Unmarshal([]byte(lastLogs.String), &inc.LastLogs); err != nil {
				inc.LastLogs = nil
			}
		}
		if lastStats.Valid {
			if err := json.Unmarshal([]byte(lastStats.String), &inc.LastStats); err != nil {
				inc.LastStats = nil
			}
		}
		if inc.At, err = time.Parse(time.RFC3339, at); err != nil {
			return nil, err
		}
		out = append(out, inc)
	}
	return out, rows.Err()
}

func joinWhere(parts []string) string {
	result := ""
	for i, p := range parts {
		if i > 0 {
			result += " AND "
		}
		result += p
	}
	return result
}

var (
	ErrObsNotFound = errors.New("observability data not found")
)
