// Package store keeps every project, every version and every log line in one
// SQLite file. If the server restarts, everything we need to carry on is here.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

var ErrNotFound = errors.New("not found")

// The states a version moves through:
//
//	waiting -> building -> starting -> live -> old
//
// It can also end as failed (never went live), crashed (went live, then
// stopped answering) or skipped (a newer version got there first).
const (
	Waiting  = "waiting"
	Building = "building"
	Starting = "starting"
	Live     = "live"
	Old      = "old"
	Failed   = "failed"
	Crashed  = "crashed"
	Skipped  = "skipped"
)

type Project struct {
	ID         int64             `json:"-"`
	Name       string            `json:"name"`
	Repo       string            `json:"repo"`
	Branch     string            `json:"branch"`
	Domain     string            `json:"domain"`
	Port       int               `json:"port"`
	HealthPath string            `json:"healthPath"`
	Env        map[string]string `json:"-"` // may hold passwords, so it never leaves the server
	Live       int64             `json:"live"`

	// These are only set for a preview, which is a project made from a pull request.
	Parent int64  `json:"-"`
	Pull   int64  `json:"pull,omitempty"` // the pull request's number
	Title  string `json:"title,omitempty"`
	Open   bool   `json:"-"`
}

type Version struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"-"`
	Number    int64  `json:"number"`
	Commit    string `json:"commit"`
	Message   string `json:"message"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Image     string `json:"-"`
	Container string `json:"-"`
	Address   string `json:"-"`
	CreatedAt int64  `json:"createdAt"`
	LiveAt    int64  `json:"liveAt"`
}

type LogLine struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(wal)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer at a time. One connection means we take turns
	// here instead of getting "database is locked" errors.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, errors.Join(fmt.Errorf("create tables: %w", err), db.Close())
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

const projectColumns = `id, name, repo, branch, domain, port, health_path, env, coalesce(live, 0),
	coalesce(parent_id, 0), coalesce(number, 0), coalesce(title, ''), coalesce(is_open, 0)
	from projects left join previews on project_id = id`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var env string
	err := row.Scan(&p.ID, &p.Name, &p.Repo, &p.Branch, &p.Domain, &p.Port, &p.HealthPath, &env, &p.Live, &p.Parent, &p.Pull, &p.Title, &p.Open)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal([]byte(env), &p.Env)
}

func (s *Store) AddProject(ctx context.Context, p Project) error {
	env, err := json.Marshal(p.Env)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `insert into projects (name, repo, branch, domain, port, health_path, env)
		values (?, ?, ?, ?, ?, ?, ?)`, p.Name, p.Repo, p.Branch, p.Domain, p.Port, p.HealthPath, string(env))
	return err
}

func (s *Store) DeleteProject(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `delete from projects where id = ?`, id)
	return err
}

func (s *Store) SetEnv(ctx context.Context, id int64, env map[string]string) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `update projects set env = ? where id = ?`, string(b), id)
	return err
}

func (s *Store) Project(ctx context.Context, name string) (Project, error) {
	return scanProject(s.db.QueryRowContext(ctx, `select `+projectColumns+` where name = ?`, name))
}

func (s *Store) ProjectByID(ctx context.Context, id int64) (Project, error) {
	return scanProject(s.db.QueryRowContext(ctx, `select `+projectColumns+` where id = ?`, id))
}

// Projects returns every project, including previews.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	return s.projects(ctx, `order by name`)
}

func (s *Store) projects(ctx context.Context, where string, args ...any) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `select `+projectColumns+` `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

const versionColumns = `id, project_id, number, commit_sha, message, state, reason, image, container, address, created_at, coalesce(live_at, 0)`

func scanVersion(row interface{ Scan(...any) error }) (Version, error) {
	var v Version
	err := row.Scan(&v.ID, &v.ProjectID, &v.Number, &v.Commit, &v.Message, &v.State, &v.Reason, &v.Image, &v.Container, &v.Address, &v.CreatedAt, &v.LiveAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}

func (s *Store) versions(ctx context.Context, where string, args ...any) ([]Version, error) {
	rows, err := s.db.QueryContext(ctx, `select `+versionColumns+` from versions `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Version{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	return list, rows.Err()
}

// AddVersion gives the new version the next number. It starts in v.State.
func (s *Store) AddVersion(ctx context.Context, v Version) (Version, error) {
	return scanVersion(s.db.QueryRowContext(ctx, `
		insert into versions (project_id, number, commit_sha, message, state, image)
		select ?1, coalesce(max(number), 0) + 1, ?2, ?3, ?4, ?5 from versions where project_id = ?1
		returning `+versionColumns, v.ProjectID, v.Commit, v.Message, v.State, v.Image))
}

func (s *Store) Version(ctx context.Context, id int64) (Version, error) {
	return scanVersion(s.db.QueryRowContext(ctx, `select `+versionColumns+` from versions where id = ?`, id))
}

// Recent returns a project's newest versions first.
func (s *Store) Recent(ctx context.Context, projectID int64, limit int) ([]Version, error) {
	return s.versions(ctx, `where project_id = ? order by number desc limit ?`, projectID, limit)
}

// NextWaiting returns the version that has waited longest.
func (s *Store) NextWaiting(ctx context.Context) (Version, error) {
	return scanVersion(s.db.QueryRowContext(ctx, `select `+versionColumns+` from versions where state = 'waiting' order by id limit 1`))
}

// LastGood returns the newest version that was live and never crashed, other
// than one running the given image.
func (s *Store) LastGood(ctx context.Context, projectID int64, notImage string) (Version, error) {
	return scanVersion(s.db.QueryRowContext(ctx, `select `+versionColumns+` from versions
		where project_id = ?1 and state = 'old' and image <> ?2
		  and image not in (select image from versions where project_id = ?1 and state = 'crashed')
		order by number desc limit 1`, projectID, notImage))
}

// InState returns every version in a state, across all projects.
func (s *Store) InState(ctx context.Context, state string) ([]Version, error) {
	return s.versions(ctx, `where state = ? order by id`, state)
}

// Save writes everything about a version that can change.
func (s *Store) Save(ctx context.Context, v Version) error {
	_, err := s.db.ExecContext(ctx, `update versions set commit_sha = ?, message = ?, state = ?, reason = ?, image = ?, container = ?, address = ? where id = ?`,
		v.Commit, v.Message, v.State, v.Reason, v.Image, v.Container, v.Address, v.ID)
	return err
}

// SetAddress records where an app moved to after a restart.
func (s *Store) SetAddress(ctx context.Context, id int64, address string) error {
	_, err := s.db.ExecContext(ctx, `update versions set address = ? where id = ?`, address, id)
	return err
}

// Forget records that a version's container or image no longer exists.
func (s *Store) Forget(ctx context.Context, id int64, image bool) error {
	q := `update versions set container = '', address = '' where id = ?`
	if image {
		q = `update versions set image = '' where id = ?`
	}
	_, err := s.db.ExecContext(ctx, q, id)
	return err
}

// Leftovers returns versions that no longer serve anyone but still have a container.
func (s *Store) Leftovers(ctx context.Context) ([]Version, error) {
	return s.versions(ctx, `where container <> '' and state in ('old', 'crashed', 'failed', 'skipped')`)
}

// SkipOlder skips the waiting versions that a newer push has replaced.
func (s *Store) SkipOlder(ctx context.Context, projectID, before int64) error {
	_, err := s.db.ExecContext(ctx, `update versions set state = 'skipped', reason = 'A newer push replaced it'
		where project_id = ? and number < ? and state = 'waiting'`, projectID, before)
	return err
}

// ErrNewerIsLive means a newer version went live while this one was building.
var ErrNewerIsLive = errors.New("a newer version is already live")

// GoLive makes v the live version. The old version, the new version and the
// project change in one transaction, so there is never more or less than one
// live version. It returns the version that was live before, if there was one.
func (s *Store) GoLive(ctx context.Context, v Version, oldState, oldReason string) (*Version, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }() // does nothing after a commit

	var before *Version
	old, err := scanVersion(tx.QueryRowContext(ctx, `select `+versionColumns+` from versions
		where id = (select live from projects where id = ?)`, v.ProjectID))
	switch {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return nil, err
	case old.Number > v.Number:
		return nil, ErrNewerIsLive
	default:
		before = &old
		if _, err := tx.ExecContext(ctx, `update versions set state = ?, reason = ? where id = ?`, oldState, oldReason, old.ID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `update versions set state = 'live', live_at = unixepoch() where id = ?`, v.ID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `update projects set live = ? where id = ?`, v.ID, v.ProjectID); err != nil {
		return nil, err
	}
	return before, tx.Commit()
}

func (s *Store) AddLog(ctx context.Context, versionID int64, text string) error {
	_, err := s.db.ExecContext(ctx, `insert into log_lines (version_id, text) values (?, ?)`, versionID, text)
	return err
}

// Logs returns up to 500 lines that come after the given one.
func (s *Store) Logs(ctx context.Context, versionID, after int64) ([]LogLine, error) {
	rows, err := s.db.QueryContext(ctx, `select id, text from log_lines where version_id = ? and id > ? order by id limit 500`, versionID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []LogLine
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.Text); err != nil {
			return nil, err
		}
		list = append(list, l)
	}
	return list, rows.Err()
}
