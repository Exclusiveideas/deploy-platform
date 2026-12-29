package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// The states a visitor's app moves through:
//
//	queued -> building -> starting -> live <-> asleep -> expired
//
// It can also end as refused (the risk check found something), failed (it
// didn't build or start) or removed (by its owner, by me or after reports).
const (
	Queued  = "queued"
	Asleep  = "asleep"
	Refused = "refused"
	Expired = "expired"
	Removed = "removed"
)

// Finding is one thing the risk check didn't like.
type Finding struct {
	File  string `json:"file"`
	Line  int    `json:"line"`
	Title string `json:"title"`
	Why   string `json:"why"`
}

type VisitorApp struct {
	ID        string    `json:"id"`
	Visitor   string    `json:"-"`
	Origin    string    `json:"-"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	Findings  []Finding `json:"findings"`
	CreatedAt int64     `json:"createdAt"`
	LiveAt    int64     `json:"liveAt"`
	Reports   int       `json:"reports"`
}

const visitorColumns = `id, visitor, origin, name, kind, state, reason, findings, created_at, live_at,
	(select count(*) from reports where app_id = visitor_apps.id)`

func scanVisitorApp(row interface{ Scan(...any) error }) (VisitorApp, error) {
	var a VisitorApp
	var findings string
	err := row.Scan(&a.ID, &a.Visitor, &a.Origin, &a.Name, &a.Kind, &a.State, &a.Reason, &findings, &a.CreatedAt, &a.LiveAt, &a.Reports)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal([]byte(findings), &a.Findings)
}

func (s *Store) AddVisitorApp(ctx context.Context, a VisitorApp) error {
	_, err := s.db.ExecContext(ctx, `insert into visitor_apps (id, visitor, origin, name, kind, state) values (?, ?, ?, ?, ?, ?)`,
		a.ID, a.Visitor, a.Origin, a.Name, a.Kind, a.State)
	return err
}

// MoveVisitorApp saves an app's new state, but only if it's still in the state
// we last saw. It returns false if someone removed the app in the meantime.
func (s *Store) MoveVisitorApp(ctx context.Context, a VisitorApp, from string) (bool, error) {
	if a.Findings == nil {
		a.Findings = []Finding{}
	}
	findings, err := json.Marshal(a.Findings)
	if err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, `update visitor_apps set kind = ?, state = ?, reason = ?, findings = ?, live_at = ?
		where id = ? and state = ?`, a.Kind, a.State, a.Reason, string(findings), a.LiveAt, a.ID, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) VisitorApp(ctx context.Context, id string) (VisitorApp, error) {
	return scanVisitorApp(s.db.QueryRowContext(ctx, `select `+visitorColumns+` from visitor_apps where id = ?`, id))
}

// VisitorApps lists the apps in any of these states, oldest first. With no
// states it lists them all.
func (s *Store) VisitorApps(ctx context.Context, states ...string) ([]VisitorApp, error) {
	query, args := `select `+visitorColumns+` from visitor_apps`, []any{}
	if len(states) > 0 {
		query += ` where state in (?` + strings.Repeat(`, ?`, len(states)-1) + `)`
		for _, state := range states {
			args = append(args, state)
		}
	}
	rows, err := s.db.QueryContext(ctx, query+` order by created_at, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []VisitorApp{}
	for rows.Next() {
		a, err := scanVisitorApp(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// ForgetVisitorApps deletes logs after two days, and what else we know about
// apps that ended after a week.
func (s *Store) ForgetVisitorApps(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `delete from visitor_log where app_id in (select id from visitor_apps
		where created_at < unixepoch() - 2 * 86400)`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `delete from visitor_apps where created_at < unixepoch() - 7 * 86400
		and state in ('refused', 'failed', 'expired', 'removed')`)
	return err
}

func (s *Store) SayToVisitor(ctx context.Context, id, text string) error {
	_, err := s.db.ExecContext(ctx, `insert into visitor_log (app_id, text) values (?, ?)`, id, text)
	return err
}

func (s *Store) VisitorLog(ctx context.Context, id string, after int64) ([]LogLine, error) {
	rows, err := s.db.QueryContext(ctx, `select id, text from visitor_log where app_id = ? and id > ? order by id limit 500`, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []LogLine
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.Text); err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	return lines, rows.Err()
}

// Report saves a complaint and returns how many different people have made one.
func (s *Store) Report(ctx context.Context, id, origin, reason, note string) (int, error) {
	if _, err := s.db.ExecContext(ctx, `insert into reports (app_id, origin, reason, note) values (?, ?, ?, ?)
		on conflict do nothing`, id, origin, reason, note); err != nil {
		return 0, err
	}
	var n int
	return n, s.db.QueryRowContext(ctx, `select count(*) from reports where app_id = ?`, id).Scan(&n)
}

type ReportRow struct {
	Reason    string `json:"reason"`
	Note      string `json:"note"`
	CreatedAt int64  `json:"createdAt"`
}

func (s *Store) Reports(ctx context.Context, id string) ([]ReportRow, error) {
	rows, err := s.db.QueryContext(ctx, `select reason, note, created_at from reports where app_id = ? order by created_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ReportRow{}
	for rows.Next() {
		var r ReportRow
		if err := rows.Scan(&r.Reason, &r.Note, &r.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// Switch reads a setting that I can turn on and off. New ones start as off.
func (s *Store) Switch(ctx context.Context, name string) (bool, error) {
	var on bool
	err := s.db.QueryRowContext(ctx, `select is_on from switches where name = ?`, name).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

func (s *Store) SetSwitch(ctx context.Context, name string, on bool) error {
	_, err := s.db.ExecContext(ctx, `insert into switches (name, is_on) values (?, ?)
		on conflict (name) do update set is_on = excluded.is_on`, name, on)
	return err
}
