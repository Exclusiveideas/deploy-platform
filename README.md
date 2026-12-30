# My own small Vercel

Push code to GitHub and it goes live on my server. If the new version doesn't
work, visitors keep seeing the old one.

[Watch it switch versions, or try the demo dashboard](https://deploy.muftau.dev)

![The front page: traffic keeps moving on version 4 while version 5 is built beside it](docs/front.webp)

## How it works

1. GitHub tells the platform about a push. The platform saves the job in SQLite,
   then builds the code, one project at a time.
2. It starts the new version next to the old one and waits until it answers.
3. It moves visitors to the new version in one step, lets the old one finish the
   requests it already has, then stops it.

It keeps the last five versions, so going back takes one click and no new build.
If a version stops answering in its first ten minutes, the platform goes back to
the last good one by itself.

A project can be:

- anything with a `Dockerfile`
- a Node.js app with a `start` script
- a website with a `build` script that writes to `dist`, `build` or `out`
- a folder with an `index.html`

Apps should listen on the port in the `PORT` setting.

### Keep files

Every version starts with a fresh disk, except for the folder `/storage`, which is also
in the `STORAGE_DIR` setting. Files there survive new versions, going back and
restarts, so it's a good place for a SQLite database. They're deleted with the project.

- For a few seconds during a switch, the old and the new version both use the folder.
  With SQLite, turn on WAL mode and set a busy timeout.
- Going back to an older version doesn't bring back older files.
- Each preview has its own folder. It starts empty and goes away with the preview.
- If your own `Dockerfile` has a `USER`, let that user write there before you switch to
  it: `RUN mkdir -p /storage && chown node /storage`.
- There's no size limit and no backup yet.

## Visitors can try it

When I open it, anyone can upload a zip file or paste a GitHub link and get their own
address for at least an hour. I don't trust any of these apps:

1. **A check** looks for things like password fields, mining and leaked keys, and shows
   the file and the reason. It can be fooled, so it isn't the protection.
2. **A locked box** is. The app is built and run in a container with no network at all,
   no rights, read-only files, and a limit on memory, processor and processes. It gets
   requests through one socket, and can't call anyone.
3. **Packages** come through a gate that only talks to npm. It looks each version up in
   the [OSV](https://osv.dev) list of malicious packages first, and install scripts
   never run.

People without an app at hand can use a sample from
[internal/visitors/samples](internal/visitors/samples). It goes through the same steps.

Nobody can hold up the others: uploads, builds, files, visits and traffic all have a
limit for each app or each place on the internet. The banner on every app is a warning,
not a wall. An app's own code can hide it.

Four apps are awake at a time. An app nobody visits goes to sleep and wakes on the next
visit. When all 20 places are taken, the oldest app that has had its hour makes room.
One switch in the dashboard removes them all.

A container shares the server's kernel, so a serious bug in Linux could still let
someone out. Don't keep anything valuable on a server that takes uploads.

## Run it

You need Go 1.27 or later, Node 22 or later, git, and Docker with its buildx plugin.
Docker Desktop includes buildx. With Colima, apps may start but not answer, because
it doesn't always pass their ports on to your Mac.

```sh
make run
```

Open `http://localhost:8080`, sign in with `local-password` and add a public
GitHub repository. An app called `hello` answers at
`http://hello.apps.localhost:8080`. GitHub can't reach your computer, so press
"Deploy the newest code" instead of pushing.

## Test it

```sh
make test    # needs Docker, because it builds and runs real projects
```

The tests keep visiting an app while it is replaced and rolled back, and fail if
a single visit fails. They also break builds, crash apps and restart the platform.

## Put it on a server

These steps are for a server where Docker and Caddy already run. Point two
addresses at the server: one for the dashboard, such as `deploy.example.com`, and
one for all projects, such as `*.apps.example.com`.

```sh
./deploy/setup.sh deploy.example.com apps.example.com
```

It makes the passwords, checks that a build can't use more than 1 GB of memory, and
starts the platform.

Then let Caddy pass visitors on:

1. Put the contents of `deploy/Caddyfile` at the top of the Caddyfile it uses now.
   Addresses that are already there keep working.
2. Connect Caddy to the network called `apps`. In its compose file, add
   `networks: [default, apps]` to the Caddy service, and this at the end:

   ```yaml
   networks:
     apps:
       external: true
   ```

3. Restart Caddy. It gets an HTTPS certificate for each project the first time
   someone visits it.

To update, run `git pull` and `docker compose up -d --build` in `deploy`. Running apps
stay up. My own server updates itself when a change reaches `main` and the tests pass:
see the `deploy` job in `.github/workflows/ci.yml`.

For private repositories, also put `GITHUB_TOKEN` in `.env`. Use a fine-grained
token that can only read the contents of those repositories.

### Go live on every push

In the GitHub repository, open Settings, Webhooks, Add webhook:

| Field | Value |
| --- | --- |
| Payload URL | `https://deploy.example.com/hooks/github` |
| Content type | `application/json` |
| Secret | `WEBHOOK_SECRET` from `deploy/.env` |
| Events | Let me select individual events: Pushes and Pull requests |

### See a pull request before it goes live

A pull request into the project's branch gets its own address, such as
`hello-pr-12.apps.example.com`. Each push updates it, and it goes away when the pull
request is merged or closed. The three newest previews on the server stay online.

- Only people who can write to the repository get previews. Pull requests from forks and
  bots don't, because that code would run on the server before anyone has read it.
- A preview never gets the project's real settings. Give previews their own under
  Settings, such as a test database.

To show the link on the pull request itself, put a `GITHUB_TOKEN` in `deploy/.env` that can
also write commit statuses on that repository.

### What other people see

Without the password, visitors get a page that explains the platform, and a demo
dashboard at `/demo`. The demo runs in their browser. It plays back logs from real
builds of two sample projects, and never calls the server.

### Let visitors upload apps

Give their apps an address that isn't yours, so a bad upload can't get your own domain
marked as dangerous. [nip.io](https://nip.io) gives you one for free: for a server at
`203.0.113.7`, add this to `deploy/.env` and run `docker compose up -d --build`.

```sh
VISITORS_DOMAIN=203-0-113-7.nip.io
```

Uploads stay closed until you open them under Visitors in the dashboard. Check first
that your hosting company allows it.

### Keep the password safe

The platform can start any container, so whoever signs in to it controls the whole
server. Projects added there run without the locked box, so I only add ones I trust.

## Where things are

| Folder | Job |
| --- | --- |
| `internal/deploy` | Takes a push from waiting to live, and back. **Start reading here** |
| `internal/store` | Projects, versions and logs, in SQLite |
| `internal/visitors` | Checks, builds, runs and removes visitors' apps |
| `internal/docker` | Builds, starts and stops containers |
| `internal/router` | The front door: sends each address to the right app |
| `internal/api` | Sign-in, GitHub's messages and everything the dashboard uses |
| `cmd/app` | Starts it all |
| `web` | The front page, the dashboard and its demo, in TypeScript and React |
| `deploy` | Everything needed to run it on a server |
