package visitors

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"deploy-platform/internal/docker"
)

// A box is a container for code we don't trust. It has no network, no rights,
// no files it can change except in memory, and a fixed share of the server.

const (
	boxImage = "node:22-alpine"
	boxUser  = 1000 // an ordinary user, called "node" in this image
	appPort  = 3000
)

//go:embed box.js
var boxJS string

type Boxes struct {
	// Dir has a folder for each app. The platform and the app's box share it, and
	// the box can only read it.
	Dir string
	// Volume is the Docker volume that Dir is on. Empty means Dir is a normal
	// folder, for when the platform itself runs outside Docker.
	Volume string
}

func (b Boxes) path(id string, more ...string) string {
	return filepath.Join(append([]string{b.Dir, id}, more...)...)
}

func (b Boxes) limits(id, name, memory, cpus string) []string {
	door := "type=bind,src=" + b.path(id, "door") + ",dst=/door,readonly"
	if b.Volume != "" {
		door = "type=volume,src=" + b.Volume + ",volume-subpath=" + id + "/door,dst=/door,readonly,volume-nocopy"
	}
	return []string{
		"--name", name, "--label", docker.Label + "=visitor",
		"--network", "none", "--mount", door,
		"--user", fmt.Sprintf("%d:%d", boxUser, boxUser), "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--read-only", "--tmpfs", "/tmp:size=64m,mode=1777", "-e", "HOME=/tmp", "--init",
		// When the server is busy, my own projects get their turn first.
		"--memory", memory, "--memory-swap", memory, "--cpus", cpus, "--cpu-shares", "128",
		"--pids-limit", "128", "--ulimit", "nofile=4096",
		"--log-opt", "max-size=1m", "--log-opt", "max-file=1",
	}
}

func dockerRun(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("docker %s: %w: %s", args[0], err, text)
	}
	return text, nil
}

// The code arrives on stdin as a tar file and the result leaves on stdout the
// same way. Everything the build prints goes to stderr, for the log.
const buildScript = `set -e
mkdir /home/node/app && cd /home/node/app && tar -x
exec 3>&1 1>&2
node -e "$BOX_JS" gate gate &
if [ -f package-lock.json ]; then npm ci; else npm install; fi
npm run build --if-present
if [ "$KIND" = site ]; then
	for d in dist build out; do
		if [ -f $d/index.html ]; then exec tar -c -C $d . >&3; fi
	done
	echo "The build made no index.html in dist, build or out"
	exit 1
fi
npm prune --omit=dev
# Next.js only needs these while building, and they take up 250 MB.
rm -rf .next/cache node_modules/@next/swc-*
exec tar -c . >&3`

var errBuild = problem("The build stopped with an error. The lines above say why")

// build turns source code into something we can run. use gets the result.
func (b Boxes) build(ctx context.Context, id, kind string, source func(io.Writer) error, say func(string), use func(io.Reader) error) error {
	name := "visitor-build-" + id
	args := append([]string{"run", "--rm", "-i"}, b.limits(id, name, "1g", "1")...)
	args = append(args,
		"--mount", "type=volume,dst=/home/node", // it belongs to the box's user, and --rm deletes it
		"-e", "BOX_JS="+boxJS, "-e", "KIND="+kind,
		"-e", "npm_config_registry=http://127.0.0.1:4873/", "-e", "npm_config_cache=/home/node/cache",
		"-e", "npm_config_ignore_scripts=true", "-e", "npm_config_audit=false", "-e", "npm_config_fund=false",
		"-e", "npm_config_update_notifier=false", "-e", "NEXT_TELEMETRY_DISABLED=1",
		boxImage, "sh", "-c", buildScript)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() { // stopping the docker command doesn't stop the container
		clean, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer done()
		_, _ = dockerRun(clean, "rm", "-f", "-v", name)
	}()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.WaitDelay = 5 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	lines := &lineWriter{say: say, left: 500}
	cmd.Stderr = lines
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = source(in) // if this fails, so does the build
		_ = in.Close()
	}()
	// The build writes to the server's real disk, so stop one that fills it up.
	var full atomic.Bool
	go func() {
		space, names := freeDisk(b.Dir)
		for ctx.Err() == nil {
			nowSpace, nowNames := freeDisk(b.Dir)
			if space-nowSpace > maxBuildDisk || names-nowNames > maxBuildFiles {
				full.Store(true)
				cancel()
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	useErr := use(out)
	if useErr != nil {
		cancel()
	}
	_, _ = io.Copy(io.Discard, out)
	err = cmd.Wait()
	lines.flush()
	switch {
	case full.Load():
		return problem("The build needed more than 1.5 GB of disk, or 200,000 files")
	case lines.killed:
		return problem("The build needed more than 1 GB of memory")
	case err != nil && useErr == nil, errors.Is(useErr, errNotTar):
		return errBuild
	}
	return useErr
}

const (
	maxBuildDisk  = 1500 << 20
	maxBuildFiles = 200_000
	// New apps wait when the server has less room than this.
	keepSpace = 3 << 30
	keepNames = 300_000
)

// freeDisk returns the free bytes, and how many more files the disk can hold.
// Even empty files use that up.
func freeDisk(dir string) (space, names int64) {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return 0, 0
	}
	names = int64(s.Ffree) //nolint:gosec // never that large
	if s.Files == 0 {
		names = 1 << 40 // some file systems have no such limit
	}
	return int64(s.Bavail) * int64(s.Bsize), names //nolint:gosec,unconvert // the types differ between systems
}

func hasRoom(dir string) bool {
	space, names := freeDisk(dir)
	return space > keepSpace && names > keepNames
}

// lineWriter passes on what a build prints, line by line, up to a limit.
type lineWriter struct {
	say    func(string)
	part   []byte
	left   int
	killed bool
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.part = append(l.part, p...)
	for {
		at := bytes.IndexByte(l.part, '\n')
		if at < 0 && len(l.part) < 500 {
			return len(p), nil
		}
		if at < 0 {
			at = len(l.part) - 1
		}
		l.line(l.part[:at+1])
		l.part = l.part[at+1:]
	}
}

func (l *lineWriter) flush() {
	if len(l.part) > 0 {
		l.line(l.part)
	}
}

func (l *lineWriter) line(b []byte) {
	text := strings.TrimSpace(strings.ToValidUTF8(string(b), "?"))
	if strings.HasSuffix(text, "Killed") {
		l.killed = true
	}
	if l.left--; l.left > 0 && text != "" {
		l.say(text)
	} else if l.left == 0 {
		l.say("(The build printed too much, so the rest is left out)")
	}
}

func image(id string) string     { return "visitor-app:" + id }
func container(id string) string { return "visitor-app-" + id }

// makeImage puts a built app in an image. Nothing of the visitor's runs here: we
// only copy files, so it's safe to do outside the box.
func (b Boxes) makeImage(ctx context.Context, id, dir string) error {
	recipe := "FROM " + boxImage + "\nCOPY box.js /box/box.js\nADD app.tar /app\nWORKDIR /app\nENV NODE_ENV=production\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(recipe), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "box.js"), []byte(boxJS), 0o644); err != nil { //nolint:gosec // it's public
		return err
	}
	_, err := dockerRun(ctx, "buildx", "build", "--builder", "default", "-q", "--label", docker.Label+"=visitor", "-t", image(id), dir)
	return err
}

func (b Boxes) start(ctx context.Context, id string) error {
	args := append([]string{"run", "-d"}, b.limits(id, container(id), "256m", "0.5")...)
	args = append(args, "-e", fmt.Sprint("PORT=", appPort), image(id),
		"sh", "-c", fmt.Sprintf("node --max-old-space-size=16 /box/box.js door %d & exec npm start", appPort))
	_, err := dockerRun(ctx, args...)
	return err
}

func (b Boxes) wake(ctx context.Context, id string) error {
	_, err := dockerRun(ctx, "start", container(id))
	return err
}

// sleep frees an app's memory. Its files stay, and anything it kept in memory
// is lost.
func (b Boxes) sleep(ctx context.Context, id string) error {
	_, err := dockerRun(ctx, "stop", "-t", "0", container(id))
	return err
}

func (b Boxes) running(ctx context.Context, id string) bool {
	out, err := dockerRun(ctx, "inspect", "-f", "{{.State.Running}}", container(id))
	return err == nil && out == "true"
}

func (b Boxes) output(ctx context.Context, id string) string {
	out, _ := dockerRun(ctx, "logs", "--tail", "30", container(id))
	return out
}

// remove deletes everything an app left behind.
func (b Boxes) remove(ctx context.Context, id string) error {
	_, err := dockerRun(ctx, "rm", "-f", container(id))
	if _, rmi := dockerRun(ctx, "rmi", "-f", image(id)); err == nil {
		err = rmi
	}
	return errors.Join(err, os.RemoveAll(b.path(id)))
}
