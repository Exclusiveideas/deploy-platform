package deploy_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-platform/internal/api"
	"deploy-platform/internal/deploy"
	"deploy-platform/internal/docker"
	"deploy-platform/internal/router"
	"deploy-platform/internal/store"
)

// These tests use real git repositories, real Docker builds and real requests.

const password, secret = "test-password", "test-webhook-secret"

type platform struct {
	t      *testing.T
	db     *store.Store
	d      *deploy.Deployer
	door   *router.Router
	url    string
	client *http.Client
	stop   func()
}

func start(t *testing.T, dbPath string) *platform {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p := &platform{t: t, db: db}
	p.door = &router.Router{Store: db, Log: log, Domain: "127.0.0.1"}
	p.d = &deploy.Deployer{Store: db, Log: log, Docker: docker.Docker{}, Changed: p.door.Reload,
		BuildTime: 2 * time.Minute, StartTime: 5 * time.Second, DrainTime: 2 * time.Second,
		CheckEvery: 200 * time.Millisecond, NewFor: time.Minute}
	p.door.Dashboard = (&api.Server{Store: db, Deployer: p.d, Log: log, Pages: http.NotFoundHandler(), Password: password,
		WebhookSecret: secret, Domain: "127.0.0.1", AppsDomain: "apps.test", AnyRepo: true}).Handler()
	ctx, cancel := context.WithCancel(context.Background())
	if err := p.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { p.d.Run(ctx) })
	wg.Go(func() { p.d.Watch(ctx) })
	srv := httptest.NewServer(p.door)
	p.url = srv.URL
	jar, _ := cookiejar.New(nil)
	p.client = &http.Client{Jar: jar, Timeout: 90 * time.Second}
	p.stop = sync.OnceFunc(func() { cancel(); wg.Wait(); srv.Close(); _ = db.Close() })
	t.Cleanup(p.stop)
	if code, body := p.api("POST", "/api/login", map[string]string{"password": password}); code != 204 {
		t.Fatalf("login: %d %s", code, body)
	}
	return p
}

func (p *platform) api(method, path string, body any) (int, string) {
	p.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, p.url+path, bytes.NewReader(b))
	res, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

// visit opens a project's public address, as a visitor would.
func (p *platform) visit(name string) (int, string) {
	req, _ := http.NewRequest("GET", p.url+"/", nil)
	req.Host = name + ".apps.test"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

func (p *platform) versions(name string) []store.Version {
	p.t.Helper()
	pr, err := p.db.Project(context.Background(), name)
	if err != nil {
		p.t.Fatal(err)
	}
	list, err := p.db.Recent(context.Background(), pr.ID, 50)
	if err != nil {
		p.t.Fatal(err)
	}
	return list
}

func (p *platform) log(v store.Version) string {
	lines, _ := p.db.Logs(context.Background(), v.ID, 0)
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}

// waitFor waits until version number n is in the wanted state.
func (p *platform) waitFor(name string, n int64, state string) store.Version {
	p.t.Helper()
	var last store.Version
	for end := time.Now().Add(100 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		for _, v := range p.versions(name) {
			if v.Number == n {
				last = v
				if v.State == state {
					return v
				}
			}
		}
	}
	p.t.Fatalf("version %d is %q (%s), want %q. Its log:\n%s", n, last.State, last.Reason, state, p.log(last))
	return last
}

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	r := repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

// commit replaces the files and returns the commit.
func (r repo) commit(message string, files map[string]string) string {
	r.t.Helper()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(r.dir, name), []byte(text), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", message)
	return r.git("rev-parse", "HEAD")
}

func node(server string) map[string]string {
	return map[string]string{"package.json": `{"name":"a","scripts":{"start":"node server.js"}}`, "server.js": server}
}

const hello = `require('http').createServer((q, r) => { if (q.url == '/die') { console.log('goodbye'); process.exit(1) } r.end('%s ' + (process.env.GREETING || '')) }).listen(process.env.PORT)`

func (p *platform) push(r repo, commit, message, signWith string) (int, string) {
	p.t.Helper()
	return p.hook("push", map[string]any{"ref": "refs/heads/main", "after": commit,
		"repository": map[string]string{"html_url": "file://" + r.dir}, "head_commit": map[string]string{"message": message}}, signWith)
}

func (p *platform) hook(event string, message map[string]any, signWith string) (int, string) {
	p.t.Helper()
	body, _ := json.Marshal(message)
	m := hmac.New(sha256.New, []byte(signWith))
	m.Write(body)
	req, _ := http.NewRequest("POST", p.url+"/hooks/github", bytes.NewReader(body))
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

func (p *platform) add(name string, r repo, more map[string]any) {
	p.t.Helper()
	body := map[string]any{"name": name, "repo": "file://" + r.dir}
	for k, v := range more {
		body[k] = v
	}
	if code, out := p.api("POST", "/api/projects", body); code != 201 {
		p.t.Fatalf("add project: %d %s", code, out)
	}
	p.t.Cleanup(func() {
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "name=^deploy-"+name+"-").Output()
		for _, id := range strings.Fields(string(out)) {
			_ = exec.Command("docker", "rm", "-f", id).Run()
		}
		for _, v := range volumes(p.t, name) {
			_ = exec.Command("docker", "volume", "rm", "-f", v).Run()
		}
	})
}

func (p *platform) mustSee(name, want string) {
	p.t.Helper()
	// The front door hears about a switch a moment after the database does.
	var code int
	var body string
	for range 20 {
		if code, body = p.visit(name); code == 200 && strings.Contains(body, want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.t.Fatalf("visitors see %d %q, want %q", code, body, want)
}

func TestPushGoesLiveWithoutDowntimeAndRollsBack(t *testing.T) {
	t.Parallel()
	p, r := start(t, filepath.Join(t.TempDir(), "p.db")), newRepo(t)
	r.commit("One", node(fmt.Sprintf(hello, "one")))
	p.add("flow", r, map[string]any{"env": map[string]string{"GREETING": "hi there"}})
	p.waitFor("flow", 1, store.Live)
	p.mustSee("flow", "one hi there")

	// Visitors keep arriving during the switch and both rollbacks.
	stop, bad, seen := make(chan struct{}), []string{}, 0
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			seen++
			if code, body := p.visit("flow"); code != 200 {
				bad = append(bad, fmt.Sprint(code, body))
			}
		}
	})
	two := r.commit("Two", node(fmt.Sprintf(hello, "two")))
	if code, _ := p.push(r, two, "Two", "a wrong secret!!"); code != 401 {
		t.Errorf("a push with the wrong signature got %d", code)
	}
	if code, out := p.push(r, two, "Two", secret); code != 202 || !strings.Contains(out, `"started":1`) {
		t.Fatalf("push: %d %s", code, out)
	}
	if _, out := p.push(r, two, "Two", secret); !strings.Contains(out, `"started":0`) {
		t.Errorf("the same push twice started another build: %s", out)
	}
	p.waitFor("flow", 2, store.Live)
	p.mustSee("flow", "two")
	first := p.waitFor("flow", 1, store.Old)
	if code, out := p.api("POST", "/api/projects/flow/rollback", map[string]int64{"version": first.ID}); code != 204 {
		t.Fatalf("roll back: %d %s", code, out)
	}
	p.waitFor("flow", 3, store.Live)
	p.mustSee("flow", "one")
	time.Sleep(3 * time.Second) // past the drain, when old containers stop
	close(stop)
	wg.Wait()
	if len(bad) > 0 {
		t.Errorf("%d of %d visits failed: %v", len(bad), seen, bad[0])
	}
	t.Logf("%d visits, %d failed", seen, len(bad))
	if out, _ := exec.Command("docker", "ps", "-q", "--filter", "name=^deploy-flow-").Output(); len(strings.Fields(string(out))) != 1 {
		t.Errorf("want one container left, got %q", out)
	}
}

func TestBrokenVersionsNeverReachVisitors(t *testing.T) {
	t.Parallel()
	p, r := start(t, filepath.Join(t.TempDir(), "p.db")), newRepo(t)
	r.commit("Good", node(fmt.Sprintf(hello, "good")))
	p.add("broken", r, nil)
	p.waitFor("broken", 1, store.Live)
	for i, c := range []struct{ name, script, server, reason string }{
		{"build error", `"build":"echo BAD LINE 7; exit 1",`, "", "the build stopped with an error"},
		{"stops at once", "", `console.log('no database'); process.exit(1)`, "stopped before it answered"},
		{"answers with errors", "", `require('http').createServer((q, r) => { r.statusCode = 500; r.end() }).listen(process.env.PORT)`, "status 500"},
	} {
		files := node(c.server)
		files["package.json"] = `{"scripts":{` + c.script + `"start":"node server.js"}}`
		p.push(r, r.commit(c.name, files), c.name, secret)
		v := p.waitFor("broken", int64(i+2), store.Failed)
		if !strings.Contains(v.Reason, c.reason) {
			t.Errorf("%s: reason is %q", c.name, v.Reason)
		}
		p.mustSee("broken", "good")
	}
	all := p.versions("broken")
	if log := p.log(all[2]); !strings.Contains(log, "BAD LINE 7") {
		t.Errorf("the build log doesn't show the error:\n%s", log)
	}
	if log := p.log(all[1]); !strings.Contains(log, "app: no database") {
		t.Errorf("the log doesn't show what the app printed:\n%s", log)
	}
}

func TestCrashSoonAfterGoingLiveRollsBackByItself(t *testing.T) {
	t.Parallel()
	p, r := start(t, filepath.Join(t.TempDir(), "p.db")), newRepo(t)
	r.commit("Good", node(fmt.Sprintf(hello, "good")))
	p.add("crash", r, nil)
	p.waitFor("crash", 1, store.Live)
	p.push(r, r.commit("Bad", node(fmt.Sprintf(hello, "bad"))), "Bad", secret)
	bad := p.waitFor("crash", 2, store.Live)
	began := time.Now()
	if _, err := http.Get("http://" + bad.Address + "/die"); err == nil {
		t.Fatal("the app should have died")
	}
	p.waitFor("crash", 3, store.Live)
	p.mustSee("crash", "good")
	t.Logf("back after %s", time.Since(began).Round(10*time.Millisecond))
	v := p.waitFor("crash", 2, store.Crashed)
	if v.Reason == "" {
		t.Error("no reason given")
	}
	if log := p.log(v); !strings.Contains(log, "app: goodbye") {
		t.Errorf("the log doesn't say what the app printed last:\n%s", log)
	}
}

func TestServerRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "p.db")
	p, r := start(t, path), newRepo(t)
	r.commit("One", node(fmt.Sprintf(hello, "one")))
	p.add("restart", r, nil)
	live := p.waitFor("restart", 1, store.Live)
	slow := node(fmt.Sprintf(hello, "two"))
	slow["package.json"] = `{"scripts":{"build":"sleep 3","start":"node server.js"}}`
	p.push(r, r.commit("Two", slow), "Two", secret)
	p.waitFor("restart", 2, store.Building)
	time.Sleep(time.Second)
	p.stop() // in the middle of a build
	if out, err := exec.Command("docker", "stop", "-t", "1", live.Container).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	p = start(t, path)
	p.mustSee("restart", "one") // the live app is back before the new build is done
	p.waitFor("restart", 2, store.Live)
	p.mustSee("restart", "two")
}

func TestWebsitesAndNewerPushes(t *testing.T) {
	t.Parallel()
	p := start(t, filepath.Join(t.TempDir(), "p.db"))
	plain := newRepo(t)
	plain.commit("Page", map[string]string{"index.html": "plain page"})
	p.add("plain", plain, nil)
	built := newRepo(t)
	built.commit("Site", map[string]string{"package.json": `{"scripts":{"build":"mkdir dist && echo built page > dist/index.html"}}`})
	p.add("built", built, nil)
	unknown := newRepo(t)
	unknown.commit("Nothing", map[string]string{"notes.txt": "x"})
	p.add("unknown", unknown, nil)
	// Three quick pushes: only the last one matters.
	for i := range 3 {
		m := fmt.Sprint("Edit ", i)
		p.push(plain, plain.commit(m, map[string]string{"index.html": m}), m, secret)
	}
	p.waitFor("built", 1, store.Live)
	p.mustSee("built", "built page")
	p.waitFor("plain", 4, store.Live)
	p.mustSee("plain", "Edit 2")
	p.waitFor("plain", 3, store.Skipped)
	if v := p.waitFor("unknown", 1, store.Failed); !strings.Contains(v.Reason, "what kind of project") {
		t.Error(v.Reason)
	}
	if code, _ := p.visit("unknown"); code != 503 {
		t.Errorf("a project with nothing live answers %d", code)
	}
	if code, _ := p.visit("nobody"); code != 404 {
		t.Errorf("an unknown address answers %d", code)
	}
}

func TestListAlwaysHasTheLiveVersion(t *testing.T) {
	t.Parallel()
	p, ctx := start(t, filepath.Join(t.TempDir(), "p.db")), context.Background()
	if err := p.db.AddProject(ctx, store.Project{Name: "old", Repo: "x", Branch: "main", Domain: "old.apps.test", Port: 3000, HealthPath: "/"}); err != nil {
		t.Fatal(err)
	}
	project, err := p.db.Project(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		v, err := p.db.AddVersion(ctx, store.Version{ProjectID: project.ID, Message: fmt.Sprint("Try ", i), State: store.Failed})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := p.db.GoLive(ctx, v, store.Old, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, path := range []string{"/api/projects", "/api/projects/old"} {
		if _, out := p.api("GET", path, nil); !strings.Contains(out, `"Try 0"`) || !strings.Contains(out, `"Try 39"`) {
			t.Errorf("%s leaves out a version: %s", path, out)
		}
	}
}

func TestDashboardIsPrivate(t *testing.T) {
	t.Parallel()
	p := start(t, filepath.Join(t.TempDir(), "p.db"))
	res, err := http.Get(p.url + "/api/projects")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("without signing in: %d", res.StatusCode)
	}
	// A page on one of our own apps' addresses tries to use your session.
	req, _ := http.NewRequest("POST", p.url+"/api/projects/x/deploy", nil)
	req.Header.Set("Sec-Fetch-Site", "same-site")
	res, err = p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("a change sent by another page: %d", res.StatusCode)
	}
	for name, body := range map[string]map[string]any{
		"name":    {"name": "Bad Name", "repo": "x"},
		"domain":  {"name": "ok", "repo": "x", "domain": "127.0.0.1"},
		"setting": {"name": "ok", "repo": "x", "env": map[string]string{"A": "1\nB=2"}},
	} {
		if code, _ := p.api("POST", "/api/projects", body); code != 400 {
			t.Errorf("bad %s was accepted: %d", name, code)
		}
	}
}
