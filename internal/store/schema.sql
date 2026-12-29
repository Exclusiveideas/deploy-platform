create table if not exists projects (
  id          integer primary key,
  name        text not null unique,
  repo        text not null,              -- https://github.com/owner/name
  branch      text not null,
  domain      text not null unique,       -- the address visitors use
  port        integer not null,           -- where the app listens inside its container
  health_path text not null,
  env         text not null,              -- settings for the app, as JSON
  live        integer references versions (id)
);

-- One row for each time we try to put a project online. Rows are never reused:
-- rolling back adds a new version that runs an old image again.
create table if not exists versions (
  id         integer primary key,
  project_id integer not null references projects (id) on delete cascade,
  number     integer not null,
  commit_sha text not null default '',
  message    text not null default '',
  state      text not null check (state in
    ('waiting', 'building', 'starting', 'live', 'old', 'failed', 'crashed', 'skipped')),
  reason     text not null default '',    -- why it failed, crashed or was skipped
  image      text not null default '',
  container  text not null default '',
  address    text not null default '',    -- host:port of the running container
  created_at integer not null default (unixepoch()),
  live_at    integer,
  unique (project_id, number)
);
create index if not exists versions_waiting on versions (id) where state = 'waiting';

create table if not exists log_lines (
  id         integer primary key,
  version_id integer not null references versions (id) on delete cascade,
  text       text not null
);
create index if not exists log_lines_version on log_lines (version_id, id);
