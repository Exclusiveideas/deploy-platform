package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Previews returns the previews of one project, or of all projects if parent is
// 0. The one that got new code last comes first.
func (s *Store) Previews(ctx context.Context, parent int64) ([]Project, error) {
	return s.projects(ctx, `where parent_id = ?1 or (?1 = 0 and parent_id is not null) order by pushed_at desc, id desc`, parent)
}

// ErrNameTaken means a normal project already has the preview's name or address.
var ErrNameTaken = errors.New("another project already uses the name or address of this preview")

// SavePreview adds the preview of a pull request, or updates it after a push.
func (s *Store) SavePreview(ctx context.Context, parent Project, pull int64, branch, title, domain string) (Project, error) {
	env, err := s.PreviewEnv(ctx, parent.ID)
	if err != nil {
		return Project{}, err
	}
	settings, err := json.Marshal(env)
	if err != nil {
		return Project{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	err = tx.QueryRowContext(ctx, `insert into projects (name, repo, branch, domain, port, health_path, env) values (?, ?, ?, ?, ?, ?, ?)
		on conflict do update set branch = excluded.branch, port = excluded.port, health_path = excluded.health_path, env = excluded.env
		where name = excluded.name and id in (select project_id from previews) returning id`,
		fmt.Sprintf("%s-pr-%d", parent.Name, pull), parent.Repo, branch, domain, parent.Port, parent.HealthPath, string(settings)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNameTaken
	}
	if err != nil {
		return Project{}, err
	}
	if _, err := tx.ExecContext(ctx, `insert into previews (project_id, parent_id, number, title) values (?, ?, ?, ?)
		on conflict do update set title = excluded.title, is_open = 1, pushed_at = unixepoch()`, id, parent.ID, pull, title); err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, err
	}
	return s.ProjectByID(ctx, id)
}

// ClosePreview says that a pull request was merged or closed.
func (s *Store) ClosePreview(ctx context.Context, parent, pull int64) error {
	_, err := s.db.ExecContext(ctx, `update previews set is_open = 0 where parent_id = ? and number = ?`, parent, pull)
	return err
}

// PreviewEnv returns the settings that a project's previews get.
func (s *Store) PreviewEnv(ctx context.Context, project int64) (map[string]string, error) {
	env, text := map[string]string{}, ""
	err := s.db.QueryRowContext(ctx, `select env from preview_settings where project_id = ?`, project).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return env, nil
	}
	if err != nil {
		return nil, err
	}
	return env, json.Unmarshal([]byte(text), &env)
}

func (s *Store) SetPreviewEnv(ctx context.Context, project int64, env map[string]string) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `insert into preview_settings (project_id, env) values (?, ?)
		on conflict do update set env = excluded.env`, project, string(b))
	return err
}
