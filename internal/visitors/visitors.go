// Package visitors lets anyone put their own app online for a while. We don't
// trust any of it: each app is checked, then built and run in a locked box.
package visitors

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"deploy-platform/internal/store"
)

const (
	places    = 20             // apps online at once, awake or asleep
	maxAwake  = 4              // apps running at once, at 256 MB each
	perOrigin = 3              // apps from one internet connection, such as an office
	keepFor   = time.Hour      // every app gets this long
	longest   = 24 * time.Hour // and up to this long when nobody needs its place
	maxVisits = 40             // requests one app may work on at the same time
	maxSent   = 2 << 30        // bytes one app may send, so nobody uses it to share films
	reportsUp = 3              // an app goes offline when this many people report it

	openSwitch = "visitors" // off until I turn it on
)

type Service struct {
	Store  *store.Store
	Log    *slog.Logger
	Boxes  Boxes
	Domain string // apps get id.Domain
	Home   string // the platform's own address, for the banner
	Secure bool   // we're behind HTTPS
	// Building is held during a build. My own projects use the same one, so the
	// server never does two builds at once.
	Building sync.Locker
	Npm      string // where packages come from
	BadList  string // where we look up harmful packages

	BuildTime  time.Duration
	StartTime  time.Duration
	SleepAfter time.Duration

	known    sync.Map
	queue    chan struct{} // wakes the builder
	checking chan struct{} // one check at a time, because unpacking takes memory
	once     sync.Once

	mu       sync.Mutex
	apps     map[string]*app
	arriving map[string]int // uploads on their way, from each place
}

// app is what we remember about an app that's online.
type app struct {
	site  http.Handler // for websites, which need no box
	door  *door
	proxy *httputil.ReverseProxy
	calls *http.Transport

	waking sync.Mutex
	// These belong to Service.mu.
	awake    bool
	busy     int // requests that need it to stay awake
	visits   int // requests right now
	lastUsed time.Time
	sent     int64 // bytes it has sent to visitors
}

func (s *Service) init() {
	s.once.Do(func() {
		s.queue, s.checking, s.apps = make(chan struct{}, 1), make(chan struct{}, 1), map[string]*app{}
		s.arriving = map[string]int{}
	})
}

// Refusal explains why we didn't take an upload at all.
type Refusal struct{ Text string }

func (r Refusal) Error() string { return r.Text }

func (s *Service) Open(ctx context.Context) (bool, error) { return s.Store.Switch(ctx, openSwitch) }

// SetOpen is the off switch. Turning it off removes every visitor's app.
func (s *Service) SetOpen(ctx context.Context, open bool) error {
	if err := s.Store.SetSwitch(ctx, openSwitch, open); err != nil || open {
		return err
	}
	apps, err := s.Store.VisitorApps(ctx, active...)
	if err != nil {
		return err
	}
	for _, a := range apps {
		err = errors.Join(err, s.Remove(ctx, a.ID, "Visitor apps are turned off for now"))
	}
	return err
}

var (
	online = []string{store.Building, store.Starting, store.Live, store.Asleep}
	active = append([]string{store.Queued}, online...)
)

// Upload takes a zip file or a GitHub link, checks it, and puts it in the queue.
// If the check finds a risk, the app comes back as refused and nothing is kept.
func (s *Service) Upload(ctx context.Context, visitor, origin, name, link string, file io.Reader) (store.VisitorApp, error) {
	s.init()
	a := store.VisitorApp{ID: strings.ToLower(rand.Text()[:12]), Visitor: visitor, Origin: origin, Name: name, State: store.Queued}
	if err := s.allowed(ctx, a); err != nil {
		return a, err
	}
	if !s.arrive(origin) {
		return a, Refusal{"Many people are uploading right now. Try again in a minute"}
	}
	defer s.arrived(origin)
	dir := s.Boxes.path(a.ID)
	if err := os.MkdirAll(filepath.Join(dir, "source"), 0o755); err != nil {
		return a, err
	}
	kept := false
	defer func() {
		if !kept {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := receive(ctx, filepath.Join(dir, "upload.zip"), link, file); err != nil {
		return a, asRefusal(err)
	}
	// Only now, so someone with a slow connection doesn't hold up the others.
	select {
	case s.checking <- struct{}{}:
		defer func() { <-s.checking }()
	case <-ctx.Done():
		return a, ctx.Err()
	}
	source, err := os.OpenRoot(filepath.Join(dir, "source"))
	if err != nil {
		return a, err
	}
	defer source.Close()
	if err := unzip(filepath.Join(dir, "upload.zip"), source); err != nil {
		return a, asRefusal(err)
	}
	_ = os.Remove(filepath.Join(dir, "upload.zip"))
	if _, a.Kind, err = recognise(source); err != nil {
		return a, asRefusal(err)
	}
	if a.Findings, err = check(source.FS()); err != nil {
		return a, asRefusal(err)
	}

	// Look again, because two uploads can arrive together.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.allowed(ctx, a); err != nil {
		return a, err
	}
	if err := s.Store.AddVisitorApp(ctx, a); err != nil {
		return a, err
	}
	if len(a.Findings) > 0 {
		a.State = store.Refused
		if _, err := s.Store.MoveVisitorApp(ctx, a, store.Queued); err != nil {
			return a, err
		}
	} else {
		kept = true
		s.nudge()
	}
	return s.Store.VisitorApp(ctx, a.ID)
}

// arrive allows a few uploads at a time, because they take disk, and two from
// one place, so nobody can take every turn with a very slow upload.
func (s *Service) arrive(origin string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := 0
	for _, n := range s.arriving {
		all += n
	}
	if all >= 10 || s.arriving[origin] >= 2 {
		return false
	}
	s.arriving[origin]++
	return true
}

func (s *Service) arrived(origin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.arriving[origin]--; s.arriving[origin] == 0 {
		delete(s.arriving, origin)
	}
}

func (s *Service) allowed(ctx context.Context, a store.VisitorApp) error {
	open, err := s.Open(ctx)
	if err != nil {
		return err
	}
	if !open {
		return Refusal{"Uploads are closed right now"}
	}
	apps, err := s.Store.VisitorApps(ctx, active...)
	if err != nil {
		return err
	}
	same, waiting := 0, 0
	for _, other := range apps {
		if other.Visitor == a.Visitor {
			return Refusal{"You already have an app here. Remove it first to upload another"}
		}
		if other.Origin == a.Origin {
			same++
		}
		if other.State == store.Queued {
			waiting++
		}
	}
	if same >= perOrigin {
		return Refusal{fmt.Sprintf("There are already %d apps from your internet connection. Try again when one of them ends", perOrigin)}
	}
	if waiting >= places {
		return Refusal{"The queue is full. Try again in a few minutes"}
	}
	return nil
}

func asRefusal(err error) error {
	var p problem
	if errors.As(err, &p) {
		return Refusal{string(p)}
	}
	return err
}

func receive(ctx context.Context, path, link string, file io.Reader) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if file == nil {
		return download(ctx, link, f)
	}
	n, err := io.Copy(f, io.LimitReader(file, maxUpload+1))
	if err != nil {
		return problem("The upload stopped halfway. Try again")
	}
	if n > maxUpload {
		return problem("The zip file is larger than 10 MB")
	}
	return f.Close()
}

// recognise works out what kind of project this is, and whether we build it.
func recognise(dir *os.Root) (build bool, kind string, err error) {
	b, err := dir.ReadFile("package.json")
	if err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(b, &pkg) != nil {
			return false, "", problem("package.json isn't valid")
		}
		if pkg.Scripts["start"] != "" {
			return true, "server", nil
		}
		if pkg.Scripts["build"] != "" {
			return true, "site", nil
		}
	}
	if _, err := dir.Stat("index.html"); err == nil {
		return false, "site", nil
	}
	return false, "", problem(`I need an index.html, or a package.json with a "start" or "build" script, in the top folder`)
}

func (s *Service) nudge() {
	select {
	case s.queue <- struct{}{}:
	default:
	}
}

func (s *Service) say(ctx context.Context, id, text string) {
	if err := s.Store.SayToVisitor(context.WithoutCancel(ctx), id, text); err != nil {
		s.Log.Error("save visitor log", "error", err)
	}
}

// move changes an app's state. It returns false if the app was removed while we
// were busy with it, and then we should stop.
func (s *Service) move(ctx context.Context, a *store.VisitorApp, to string) bool {
	from := a.State
	a.State = to
	ok, err := s.Store.MoveVisitorApp(context.WithoutCancel(ctx), *a, from)
	if err != nil {
		s.Log.Error("save visitor app", "error", err)
	}
	return ok && err == nil
}

// Remove takes an app offline for good.
func (s *Service) Remove(ctx context.Context, id, reason string) error {
	return s.end(ctx, id, store.Removed, reason)
}

func (s *Service) end(ctx context.Context, id, state, reason string) error {
	s.init()
	ctx = context.WithoutCancel(ctx)
	for {
		a, err := s.Store.VisitorApp(ctx, id)
		if err != nil {
			return err
		}
		if !isActive(a.State) {
			return nil
		}
		a.Reason = reason
		if s.move(ctx, &a, state) {
			break // otherwise it moved on just now, so look again
		}
	}
	s.forget(id)
	return s.Boxes.remove(ctx, id)
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	one := s.apps[id]
	delete(s.apps, id)
	s.mu.Unlock()
	if one != nil && one.door != nil {
		one.door.close()
		one.calls.CloseIdleConnections()
	}
}

func isActive(state string) bool {
	for _, s := range active {
		if s == state {
			return true
		}
	}
	return false
}

// Report saves a complaint. After a few from different people, the app goes
// offline without waiting for me.
func (s *Service) Report(ctx context.Context, id, origin, reason, note string) error {
	a, err := s.Store.VisitorApp(ctx, id)
	if err != nil {
		return err
	}
	if !isActive(a.State) {
		return nil
	}
	n, err := s.Store.Report(ctx, id, origin, reason, note)
	if err != nil {
		return err
	}
	s.Log.Warn("visitor app reported", "app", id, "reason", reason, "reports", n)
	if n >= reportsUp {
		return s.Remove(ctx, id, "Several people reported this app")
	}
	return nil
}

// Times says how long an app is sure to stay, and when it ends at the latest.
func Times(a store.VisitorApp) (sure, latest int64) {
	if a.LiveAt == 0 {
		return 0, 0
	}
	return a.LiveAt + int64(keepFor.Seconds()), a.LiveAt + int64(longest.Seconds())
}

// Ahead counts the apps in the queue before this one.
func (s *Service) Ahead(ctx context.Context, id string) (int, error) {
	waiting, err := s.Store.VisitorApps(ctx, store.Queued)
	if err != nil {
		return 0, err
	}
	for i, a := range waiting {
		if a.ID == id {
			return i, nil
		}
	}
	return 0, nil
}

func (s *Service) URL(id string) string {
	if s.Secure {
		return "https://" + id + "." + s.Domain
	}
	return "http://" + id + "." + s.Domain
}
