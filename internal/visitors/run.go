package visitors

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deploy-platform/internal/store"
)

// Run builds waiting apps one at a time until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	s.init()
	for ctx.Err() == nil {
		if s.next(ctx) {
			continue
		}
		select {
		case <-ctx.Done():
		case <-s.queue:
		case <-time.After(5 * time.Second):
		}
	}
}

// next builds the app at the front of the queue. It returns false if there is
// none, or no room for it yet.
func (s *Service) next(ctx context.Context) bool {
	waiting, err := s.Store.VisitorApps(ctx, store.Queued)
	if err != nil {
		if ctx.Err() == nil {
			s.Log.Error("look for visitor apps", "error", err)
		}
		return false
	}
	if len(waiting) == 0 || !s.makeRoom(ctx) {
		return false
	}
	s.Building.Lock()
	defer s.Building.Unlock()
	a, err := s.Store.VisitorApp(ctx, waiting[0].ID)
	if err != nil || a.State != store.Queued || !s.move(ctx, &a, store.Building) {
		return true // it was removed while we waited for our turn
	}
	err = s.launch(ctx, &a)
	switch {
	case err == nil:
		return true
	case ctx.Err() != nil:
		return true // we're shutting down, and Recover puts it back in the queue
	}
	a.Reason = "Something went wrong on the server. Try again"
	var p problem
	if errors.As(err, &p) {
		a.Reason = string(p)
	} else {
		s.Log.Error("launch visitor app", "app", a.ID, "error", err)
	}
	if len(a.Findings) > 0 {
		s.move(ctx, &a, store.Refused)
	} else {
		s.say(ctx, a.ID, a.Reason)
		s.move(ctx, &a, store.Failed)
	}
	s.forget(a.ID)
	if err := s.Boxes.remove(ctx, a.ID); err != nil {
		s.Log.Error("clean up visitor app", "app", a.ID, "error", err)
	}
	return true
}

// makeRoom checks that there's a place and enough disk for one more app. If not, the oldest app
// that has had its hour makes room.
func (s *Service) makeRoom(ctx context.Context) bool {
	apps, err := s.Store.VisitorApps(ctx, online...)
	if err != nil {
		s.Log.Error("count visitor apps", "error", err)
		return false
	}
	if len(apps) < places && hasRoom(s.Boxes.Dir) {
		return true
	}
	for _, a := range apps {
		if sure, _ := Times(a); sure == 0 || sure > time.Now().Unix() {
			continue
		}
		if err := s.end(ctx, a.ID, store.Expired, "Its hour was over and someone else needed the place"); err != nil {
			s.Log.Error("make room", "error", err)
			return false
		}
		return true
	}
	return false
}

func (s *Service) launch(ctx context.Context, a *store.VisitorApp) error {
	source, err := os.OpenRoot(s.Boxes.path(a.ID, "source"))
	if err != nil {
		return err
	}
	defer source.Close()
	build, kind, err := recognise(source)
	if err != nil {
		return err
	}
	a.Kind = kind
	if build {
		if err := s.build(ctx, a, source); err != nil {
			return err
		}
	} else {
		s.say(ctx, a.ID, "Found a plain website, so there's nothing to build")
		if err := os.Rename(s.Boxes.path(a.ID, "source"), s.Boxes.path(a.ID, "site")); err != nil {
			return err
		}
	}
	_ = os.RemoveAll(s.Boxes.path(a.ID, "source"))
	if a.Kind == "site" {
		// The build may have made something that wasn't in the source.
		if err := s.checkSite(a); err != nil {
			return err
		}
	}
	if !s.move(ctx, a, store.Starting) {
		return problem("The app was removed")
	}
	s.say(ctx, a.ID, "Starting the app")
	if err := s.open(ctx, *a); err != nil {
		return err
	}
	if a.Kind == "server" {
		if err := s.firstStart(ctx, a.ID); err != nil {
			return err
		}
	}
	a.LiveAt = time.Now().Unix()
	if !s.move(ctx, a, store.Live) {
		return problem("The app was removed")
	}
	s.say(ctx, a.ID, "Live at "+s.URL(a.ID))
	return nil
}

func (s *Service) checkSite(a *store.VisitorApp) error {
	site, err := os.OpenRoot(s.Boxes.path(a.ID, "site"))
	if err != nil {
		return err
	}
	defer site.Close()
	if a.Findings, err = check(site.FS()); err != nil {
		return err
	}
	if len(a.Findings) > 0 {
		return problem("The finished website contains something that isn't allowed")
	}
	return nil
}

func (s *Service) build(ctx context.Context, a *store.VisitorApp, source *os.Root) error {
	s.say(ctx, a.ID, "Found a Node.js project. Building it in a locked box")
	doorDir := s.Boxes.path(a.ID, "door")
	if err := os.MkdirAll(doorDir, 0o755); err != nil { //nolint:gosec // the box runs as another user
		return err
	}
	socket := filepath.Join(doorDir, "gate.sock")
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(socket, 0o666); err != nil { //nolint:gosec // same
		return err
	}
	g := &gate{npm: s.Npm, badList: s.BadList, known: &s.known}
	g.left.Store(maxDownload)
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { _ = srv.Serve(fewCalls{l, make(chan struct{}, 64)}) }()
	defer srv.Close()

	limited, cancel := context.WithTimeout(ctx, s.BuildTime)
	defer cancel()
	image := s.Boxes.path(a.ID, "image")
	if err := os.MkdirAll(image, 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(image) }()
	err = s.Boxes.build(limited, a.ID, a.Kind,
		func(w io.Writer) error { return pack(source.FS(), w) },
		func(line string) { s.say(ctx, a.ID, line) },
		func(r io.Reader) error {
			if a.Kind == "server" {
				return saveApp(r, filepath.Join(image, "app.tar"))
			}
			if err := os.MkdirAll(s.Boxes.path(a.ID, "site"), 0o755); err != nil {
				return err
			}
			site, err := os.OpenRoot(s.Boxes.path(a.ID, "site"))
			if err != nil {
				return err
			}
			defer site.Close()
			return saveSite(r, site)
		})
	g.mu.Lock()
	bad := g.bad
	g.mu.Unlock()
	switch {
	case bad != "":
		a.Findings = []store.Finding{{File: "package.json", Title: "Uses a harmful package",
			Why: bad + " is on the public list of harmful packages. It may have come along with another package."}}
		return problem("The app uses a harmful package")
	case err != nil && errors.Is(limited.Err(), context.DeadlineExceeded):
		return problem(fmt.Sprintf("The build took longer than %s, so I stopped it", s.BuildTime))
	case err != nil && g.left.Load() < 0:
		return problem("The app's packages are too large")
	case err != nil:
		return err
	}
	if a.Kind == "server" {
		return s.Boxes.makeImage(ctx, a.ID, image)
	}
	return nil
}

// open prepares everything we need to pass requests on to an app.
func (s *Service) open(ctx context.Context, a store.VisitorApp) error {
	one := &app{lastUsed: time.Now()}
	if a.Kind == "site" {
		one.site = site(s.Boxes.path(a.ID, "site"))
	} else {
		dir := s.Boxes.path(a.ID, "door")
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // the box runs as another user
			return err
		}
		d, err := openDoor(filepath.Join(dir, "app.sock"))
		if err != nil {
			return err
		}
		one.door = d
		one.calls = &http.Transport{DialContext: d.dial, MaxConnsPerHost: 32, IdleConnTimeout: 30 * time.Second,
			ResponseHeaderTimeout: 40 * time.Second}
		one.proxy = &httputil.ReverseProxy{Transport: one.calls,
			Rewrite: func(p *httputil.ProxyRequest) {
				p.Out.URL.Scheme, p.Out.URL.Host = "http", "app"
				p.Out.Header.Set("X-Forwarded-Host", p.In.Host)
				p.Out.Header["X-Forwarded-Proto"] = p.In.Header["X-Forwarded-Proto"]
				p.Out.Header.Del("Accept-Encoding") // so we can read the page and add the banner
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				page(w, http.StatusBadGateway, "This app isn't answering", "It may have stopped. Open the page again to restart it.")
			}}
	}
	s.mu.Lock()
	s.apps[a.ID] = one
	s.mu.Unlock()
	return ctx.Err()
}

func (s *Service) firstStart(ctx context.Context, id string) error {
	s.mu.Lock()
	one := s.apps[id]
	s.mu.Unlock()
	if one == nil {
		return problem("The app was removed")
	}
	done, err := s.use(ctx, one, id, s.Boxes.start)
	if err != nil {
		if errors.Is(err, errBusy) {
			return problem("The server is full right now. Try again in a few minutes")
		}
		return err
	}
	defer done()
	client := &http.Client{Transport: one.calls, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for deadline := time.Now().Add(s.StartTime); ; time.Sleep(200 * time.Millisecond) {
		res, err := client.Get("http://app/")
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode < 500 {
				return nil
			}
		}
		stopped := !s.Boxes.running(ctx, id)
		if !stopped && time.Now().Before(deadline) && ctx.Err() == nil {
			continue
		}
		for line := range strings.Lines(s.Boxes.output(ctx, id)) {
			s.say(ctx, id, "app: "+strings.TrimSpace(line))
		}
		if stopped {
			return problem("The app stopped as soon as it started. The lines above may say why")
		}
		return problem("The app didn't answer. It should listen on the port in the PORT setting")
	}
}

var errBusy = errors.New("every place is in use")

// use makes sure an app is awake, waking it with start if needed. Call done when
// the request is over, so we know when nobody is using the app.
func (s *Service) use(ctx context.Context, one *app, id string, start func(context.Context, string) error) (done func(), err error) {
	one.waking.Lock() // visitors who arrive together wake it once
	defer one.waking.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	s.mu.Lock()
	if !one.awake {
		if err := s.makeAwakeRoom(ctx); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		one.awake = true // takes the place, so nobody else can
	} else {
		start = nil
	}
	one.busy++
	one.lastUsed = time.Now()
	s.mu.Unlock()
	done = func() {
		s.mu.Lock()
		one.busy--
		one.lastUsed = time.Now()
		s.mu.Unlock()
	}
	if start == nil {
		return done, nil
	}
	one.door.hangUp()
	if err := start(ctx, id); err != nil {
		s.mu.Lock()
		one.awake = false
		s.mu.Unlock()
		done()
		return nil, err
	}
	s.setAsleep(ctx, id, false)
	return done, nil
}

// makeAwakeRoom puts the app that was used longest ago to sleep if all places
// are taken. Call it with s.mu held.
func (s *Service) makeAwakeRoom(ctx context.Context) error {
	awake, oldest := 0, ""
	for id, one := range s.apps {
		if !one.awake {
			continue
		}
		awake++
		if one.busy == 0 && time.Since(one.lastUsed) > 5*time.Second && (oldest == "" || one.lastUsed.Before(s.apps[oldest].lastUsed)) {
			oldest = id
		}
	}
	if awake < maxAwake {
		return nil
	}
	if oldest == "" {
		return errBusy
	}
	return s.putToSleep(ctx, oldest)
}

// putToSleep needs s.mu held, so no request can arrive halfway.
func (s *Service) putToSleep(ctx context.Context, id string) error {
	one := s.apps[id]
	if err := s.Boxes.sleep(ctx, id); err != nil {
		return err
	}
	one.awake = false
	one.calls.CloseIdleConnections()
	one.door.hangUp()
	s.setAsleep(ctx, id, true)
	return nil
}

func (s *Service) setAsleep(ctx context.Context, id string, asleep bool) {
	a, err := s.Store.VisitorApp(ctx, id)
	if err != nil {
		return
	}
	if asleep && a.State == store.Live {
		s.move(ctx, &a, store.Asleep)
	} else if !asleep && a.State == store.Asleep {
		s.move(ctx, &a, store.Live)
	}
}

// Sweep ends apps whose time is up and puts unused ones to sleep.
func (s *Service) Sweep(ctx context.Context) {
	s.init()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		apps, err := s.Store.VisitorApps(ctx, store.Live, store.Asleep)
		if err != nil {
			continue
		}
		for _, a := range apps {
			if _, latest := Times(a); time.Now().Unix() >= latest {
				if err := s.end(ctx, a.ID, store.Expired, "Its time was up"); err != nil {
					s.Log.Error("end visitor app", "app", a.ID, "error", err)
				}
				s.nudge()
				continue
			}
			if a.Kind == "server" {
				s.rest(ctx, a.ID)
			}
		}
		if err := s.Store.ForgetVisitorApps(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("forget old visitor apps", "error", err)
		}
	}
}

// rest puts an app to sleep if nobody used it for a while or if it stopped.
func (s *Service) rest(ctx context.Context, id string) {
	s.mu.Lock()
	one := s.apps[id]
	awake := one != nil && one.awake
	s.mu.Unlock()
	if !awake || !one.waking.TryLock() {
		return
	}
	defer one.waking.Unlock()
	stopped := !s.Boxes.running(ctx, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.apps[id] == one && one.awake && (stopped || one.busy == 0 && time.Since(one.lastUsed) > s.SleepAfter) {
		if err := s.putToSleep(ctx, id); err != nil {
			s.Log.Error("put visitor app to sleep", "app", id, "error", err)
		}
	}
}

// Recover runs once when we start. Apps that were online go to sleep and wake on
// the next visit. Builds that were cut short go back in the queue.
func (s *Service) Recover(ctx context.Context) error {
	s.init()
	if _, err := dockerRun(ctx, "image", "inspect", boxImage); err != nil {
		if _, err := dockerRun(ctx, "pull", "-q", boxImage); err != nil {
			return err
		}
	}
	apps, err := s.Store.VisitorApps(ctx, active...)
	if err != nil {
		return err
	}
	for _, a := range apps {
		switch a.State {
		case store.Building, store.Starting:
			_, _ = dockerRun(ctx, "rm", "-f", container(a.ID), "visitor-build-"+a.ID)
			if _, err := os.Stat(s.Boxes.path(a.ID, "source")); err != nil {
				if err := s.end(ctx, a.ID, store.Failed, "The server restarted. Upload the app again"); err != nil {
					return err
				}
				continue
			}
			_ = os.RemoveAll(s.Boxes.path(a.ID, "site"))
			s.say(ctx, a.ID, "The server restarted, so I'm building this again")
			s.move(ctx, &a, store.Queued)
		case store.Live, store.Asleep:
			if err := s.open(ctx, a); err != nil {
				return err
			}
			if a.Kind != "server" {
				continue
			}
			if err := s.Boxes.sleep(ctx, a.ID); err != nil {
				if err := s.end(ctx, a.ID, store.Expired, "The server lost this app. Upload it again"); err != nil {
					return err
				}
				continue
			}
			s.setAsleep(ctx, a.ID, true)
		}
	}
	return nil
}
