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

-- A preview is a project of its own, made from a pull request on another project.
create table if not exists previews (
  project_id integer primary key references projects (id) on delete cascade,
  parent_id  integer not null references projects (id) on delete cascade,
  number     integer not null,            -- of the pull request
  title      text not null,
  is_open    integer not null default 1,
  pushed_at  integer not null default (unixepoch())
);

-- Previews never get a project's real settings. These are the ones they do get.
create table if not exists preview_settings (
  project_id integer primary key references projects (id) on delete cascade,
  env        text not null
);

-- Apps that visitors uploaded. We don't trust any of them.
create table if not exists visitor_apps (
  id         text primary key,            -- random, and the first part of its address
  visitor    text not null,               -- a random number in their cookie
  origin     text not null,               -- a scrambled IP address, to limit one place's uploads
  name       text not null,
  kind       text not null default '',    -- "server" runs in a box, "site" is only files
  state      text not null check (state in
    ('queued', 'building', 'starting', 'live', 'asleep', 'refused', 'failed', 'expired', 'removed')),
  reason     text not null default '',
  findings   text not null default '[]',  -- what the risk check found, as JSON
  created_at integer not null default (unixepoch()),
  live_at    integer not null default 0
);
create index if not exists visitor_apps_state on visitor_apps (state);

create table if not exists visitor_log (
  id     integer primary key,
  app_id text not null references visitor_apps (id) on delete cascade,
  text   text not null
);
create index if not exists visitor_log_app on visitor_log (app_id, id);

create table if not exists reports (
  app_id     text not null references visitor_apps (id) on delete cascade,
  origin     text not null,
  reason     text not null,
  note       text not null,
  created_at integer not null default (unixepoch()),
  primary key (app_id, origin)            -- one per person
);

create table if not exists switches (
  name text primary key,
  is_on integer not null
);
