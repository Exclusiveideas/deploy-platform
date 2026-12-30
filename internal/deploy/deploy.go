// Package deploy takes a version from waiting to live, and brings back the last
// good one when a new version crashes.
package deploy

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"deploy-platform/internal/docker"
	"deploy-platform/internal/store"
)

type Deployer struct {
	Store  *store.Store
	Docker docker.Docker
	Log    *slog.Logger
	// Changed tells the front door that a project has a new live version.
	Changed func(context.Context) error
	// GitHubToken lets us read private repositories. It can be empty.
	GitHubToken string
	// GitHubAPI is where we tell GitHub about previews.
	GitHubAPI string
	Secure    bool // our addresses start with https

	BuildTime  time.Duration // how long a build may take
	StartTime  time.Duration // how long an app may take to start answering
	DrainTime  time.Duration // how long the old version keeps running after the switch
	CheckEvery time.Duration // how often we check that live apps still answer
	NewFor     time.Duration // a crash this soon after going live is blamed on the new version

	// Building is held during a build, so the server never does two at once.
	Building sync.Mutex

	// goingLive is held while a version goes live, so a rollback and a build
	// that finish together take turns.
	goingLive sync.Mutex
	wake      chan struct{}
	once      sync.Once
}

func (d *Deployer) init() { d.once.Do(func() { d.wake = make(chan struct{}, 1) }) }

// Push adds a version to the queue.
func (d *Deployer) Push(ctx context.Context, p store.Project, commit, message string) (store.Version, error) {
	d.init()
	v, err := d.Store.AddVersion(ctx, store.Version{ProjectID: p.ID, Commit: commit, Message: message, State: store.Waiting})
	if err != nil {
		return v, err
	}
	if err := d.Store.SkipOlder(ctx, p.ID, v.Number); err != nil {
		return v, err
	}
	d.Wake()
	return v, nil
}

// Wake makes Run look for work now.
func (d *Deployer) Wake() {
	d.init()
	select {
	case d.wake <- struct{}{}:
	default: // already awake
	}
}

// Run builds waiting versions one at a time until ctx is cancelled.
func (d *Deployer) Run(ctx context.Context) {
	d.init()
	for ctx.Err() == nil {
		d.tidyPreviews(ctx)
		v, err := d.Store.NextWaiting(ctx)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
				d.Log.Error("look for work", "error", err)
			}
			select {
			case <-ctx.Done():
			case <-d.wake:
			case <-time.After(5 * time.Second):
			}
			continue
		}
		d.deploy(ctx, v)
	}
}

func (d *Deployer) deploy(ctx context.Context, v store.Version) {
	err := d.buildAndSwitch(ctx, &v)
	if err == nil {
		return
	}
	if ctx.Err() != nil {
		return // we're shutting down, and Recover will start this version again
	}
	v.State, v.Reason = store.Failed, err.Error()
	if errors.Is(err, store.ErrNewerIsLive) {
		v.State, v.Reason = store.Skipped, "A newer version is already live"
	}
	d.say(ctx, v, v.Reason)
	if v.State == store.Failed {
		d.say(ctx, v, "Nothing changed for your visitors")
	}
	if err := d.Docker.Remove(ctx, v.Container); err != nil {
		d.Log.Error("remove container", "error", err)
	}
	if err := d.Store.Save(ctx, v); err != nil {
		d.Log.Error("save version", "error", err)
	}
	d.tellGitHub(ctx, v)
}

func (d *Deployer) buildAndSwitch(ctx context.Context, v *store.Version) error {
	p, err := d.Store.ProjectByID(ctx, v.ProjectID)
	if err != nil {
		return err
	}
	v.State = store.Building
	if err := d.Store.Save(ctx, *v); err != nil {
		return err
	}
	d.tellGitHub(ctx, *v)
	if v.Image == "" { // it has one if a restart cut us short after the build
		if err := d.build(ctx, p, v); err != nil {
			return err
		}
	}
	if err := d.switchTo(ctx, p, v, store.Old, ""); err != nil {
		return err
	}
	d.tellGitHub(ctx, *v)
	return nil
}

func (d *Deployer) build(ctx context.Context, p store.Project, v *store.Version) error {
	d.Building.Lock()
	defer d.Building.Unlock()
	buildCtx, cancel := context.WithTimeout(ctx, d.BuildTime)
	defer cancel()
	dir, err := os.MkdirTemp("", "build")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	d.say(ctx, *v, "Getting the code from "+p.Repo)
	if err := d.fetch(buildCtx, p, v, dir); err != nil {
		return tooSlow(buildCtx, d.BuildTime, err)
	}
	found, err := writeRecipe(dir)
	if err != nil {
		return err
	}
	d.say(ctx, *v, found)
	image := fmt.Sprintf("deploy-%s:%d", p.Name, v.Number)
	if err := d.Docker.Build(buildCtx, dir, image, func(line string) { d.say(ctx, *v, line) }); err != nil {
		return tooSlow(buildCtx, d.BuildTime, errors.New("the build stopped with an error. The lines above say why"))
	}
	v.Image = image
	return d.Store.Save(ctx, *v)
}

func tooSlow(ctx context.Context, limit time.Duration, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("the build took longer than %s, so I stopped it", limit)
	}
	return err
}

// fetch downloads one commit, or the newest one on the branch if we don't know
// which commit we want.
func (d *Deployer) fetch(ctx context.Context, p store.Project, v *store.Version, dir string) error {
	want := v.Commit
	if want == "" {
		want = p.Branch
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"fetch", "-q", "--depth", "1", "--", p.Repo, want},
		{"checkout", "-q", "FETCH_HEAD"},
	} {
		if _, err := d.git(ctx, dir, args...); err != nil {
			return err
		}
	}
	about, err := d.git(ctx, dir, "log", "-1", "--format=%H%n%s")
	if err != nil {
		return err
	}
	v.Commit, v.Message, _ = strings.Cut(about, "\n")
	return d.Store.Save(ctx, *v)
}

func (d *Deployer) git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if d.GitHubToken != "" {
		// Through the environment, so the token isn't visible in the list of
		// running programs. Git sends it to github.com only.
		login := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + d.GitHubToken))
		cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+login)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s failed: %s", args[0], strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// switchTo starts a version next to the one that's live, waits until it
// answers, and only then sends visitors to it.
func (d *Deployer) switchTo(ctx context.Context, p store.Project, v *store.Version, oldState, oldReason string) error {
	d.goingLive.Lock()
	defer d.goingLive.Unlock()
	if _, err := d.Store.ProjectByID(ctx, p.ID); err != nil {
		return err // it was deleted while we waited
	}

	v.State, v.Container = store.Starting, fmt.Sprintf("deploy-%s-%d", p.Name, v.Number)
	if err := d.Store.Save(ctx, *v); err != nil {
		return err
	}
	// Left over from an attempt that was cut short.
	if err := d.Docker.Remove(ctx, v.Container); err != nil {
		return err
	}
	d.say(ctx, *v, "Starting the new version")
	memory := "512m"
	if p.Pull > 0 {
		memory = "256m"
	}
	address, err := d.Docker.Start(ctx, docker.App{Name: v.Container, Image: v.Image, Port: p.Port, Env: p.Env, Memory: memory, Storage: storage(p)})
	if err != nil {
		return err
	}
	v.Address = address
	if err := d.Store.Save(ctx, *v); err != nil {
		return err
	}
	if err := d.waitUntilHealthy(ctx, p, *v); err != nil {
		d.sayOutput(ctx, *v)
		return err
	}
	before, err := d.Store.GoLive(ctx, *v, oldState, oldReason)
	if err != nil {
		return err
	}
	v.State = store.Live
	if err := d.Changed(ctx); err != nil {
		d.Log.Error("tell the front door", "error", err)
	}
	d.say(ctx, *v, "Live at "+p.Domain)
	if before != nil {
		// Requests that already reached the old version get time to finish.
		time.AfterFunc(d.DrainTime, func() {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			d.cleanUp(clean, *before)
			d.removeOldImages(clean, p)
		})
	}
	return nil
}

// storage names the volume with a project's files. All versions share it, also
// while the old one finishes. A preview is a project too, so it gets its own.
func storage(p store.Project) string { return "deploy-" + p.Name + "-storage" }

func (d *Deployer) waitUntilHealthy(ctx context.Context, p store.Project, v store.Version) error {
	deadline := time.Now().Add(d.StartTime)
	for {
		err := Healthy(ctx, v.Address, p.HealthPath)
		if err == nil {
			return nil
		}
		if !d.Docker.Running(ctx, v.Container) {
			return errors.New("the app stopped before it answered")
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the app didn't answer properly within %s: %w", d.StartTime, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

var checker = &http.Client{
	Timeout: 5 * time.Second,
	// A redirect is a proper answer. We don't need to follow it.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Healthy asks an app for one page. Any answer below 400 counts as healthy.
func Healthy(ctx context.Context, address, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
	if err != nil {
		return err
	}
	res, err := checker.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return fmt.Errorf("%s answered with status %d", path, res.StatusCode)
	}
	return nil
}

// keepImages is how many different builds of each project we keep to go back to.
const keepImages = 5

func (d *Deployer) removeOldImages(ctx context.Context, p store.Project) {
	list, err := d.Store.Recent(ctx, p.ID, 200)
	if err != nil {
		d.Log.Error("look for old images", "error", err)
		return
	}
	most, kept := keepImages, map[string]bool{}
	if p.Pull > 0 {
		most = 1
	}
	for _, v := range list {
		busy := v.State == store.Live || v.State == store.Starting || v.State == store.Building
		if v.Image == "" || kept[v.Image] {
			continue
		}
		if busy || (v.State == store.Old && len(kept) < most) {
			kept[v.Image] = true
		}
	}
	for _, v := range list {
		if v.Image == "" || kept[v.Image] {
			continue
		}
		// Several versions can share an image, so it may already be gone.
		_ = d.Docker.RemoveImage(ctx, v.Image)
		if err := d.Store.Forget(ctx, v.ID, true); err != nil {
			d.Log.Error("forget old image", "error", err)
		}
	}
}

func (d *Deployer) cleanUp(ctx context.Context, v store.Version) {
	if err := d.Docker.Remove(ctx, v.Container); err != nil {
		d.Log.Error("remove container", "error", err)
		return
	}
	if err := d.Store.Forget(ctx, v.ID, false); err != nil {
		d.Log.Error("forget container", "error", err)
	}
}

// sayOutput copies the last things an app printed to its log. We do this before
// its container goes away, because that's usually where the reason is.
func (d *Deployer) sayOutput(ctx context.Context, v store.Version) {
	out, err := d.Docker.Output(ctx, v.Container, 30)
	if err != nil {
		return
	}
	for line := range strings.Lines(out) {
		d.say(ctx, v, "app: "+strings.TrimRight(line, "\n"))
	}
}

// say adds a line to the version's log.
func (d *Deployer) say(ctx context.Context, v store.Version, text string) {
	if err := d.Store.AddLog(ctx, v.ID, text); err != nil && ctx.Err() == nil {
		d.Log.Error("write log", "error", err)
	}
}
