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
stay up.

For private repositories, also put `GITHUB_TOKEN` in `.env`. Use a fine-grained
token that can only read the contents of those repositories.

### Go live on every push

In the GitHub repository, open Settings, Webhooks, Add webhook:

| Field | Value |
| --- | --- |
| Payload URL | `https://deploy.example.com/hooks/github` |
| Content type | `application/json` |
| Secret | `WEBHOOK_SECRET` from `deploy/.env` |
| Events | Just the push event |

### What other people see

Without the password, visitors get a page that explains the platform, and a demo
dashboard at `/demo`. The demo runs in their browser. It plays back logs from real
builds of two sample projects, and never calls the server.

### Keep the password safe

The platform can start any container, so whoever signs in to it controls the whole
server. It is only for projects I trust.

## Where things are

| Folder | Job |
| --- | --- |
| `internal/deploy` | Takes a push from waiting to live, and back. **Start reading here** |
| `internal/store` | Projects, versions and logs, in SQLite |
| `internal/docker` | Builds, starts and stops containers |
| `internal/router` | The front door: sends each address to the right app |
| `internal/api` | Sign-in, GitHub's messages and everything the dashboard uses |
| `cmd/app` | Starts it all |
| `web` | The front page, the dashboard and its demo, in TypeScript and React |
| `deploy` | Everything needed to run it on a server |
