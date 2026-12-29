package visitors_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"deploy-platform/internal/api"
	"deploy-platform/internal/deploy"
	"deploy-platform/internal/router"
	"deploy-platform/internal/store"
	"deploy-platform/internal/visitors"
)

// These tests upload real zip files, and build and run them in real boxes.

type files map[string]string

type platform struct {
	t    *testing.T
	db   *store.Store
	v    *visitors.Service
	url  string
	npm  *httptest.Server
	dir  string
	stop func()
}

// Only this package is on the test's list of harmful packages.
const harmful = "bad-thing"

func start(t *testing.T, dir string) *platform {
	t.Helper()
	db, err := store.Open(dir + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p := &platform{t: t, db: db, dir: dir}
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"`+harmful+`"`) {
			_, _ = io.WriteString(w, `{"results":[{"vulns":[{"id":"MAL-2026-1"}]}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{}]}`)
	}))
	p.npm = httptest.NewServer(fakeNpm())
	d := &deploy.Deployer{Store: db, Log: log}
	p.v = &visitors.Service{Store: db, Log: log, Boxes: visitors.Boxes{Dir: dir}, Domain: "guests.test", Home: "http://home.test",
		Building: &d.Building, Npm: p.npm.URL, BadList: list.URL,
		BuildTime: 40 * time.Second, StartTime: 10 * time.Second, SleepAfter: time.Hour}
	door := &router.Router{Store: db, Log: log, Domain: "127.0.0.1", Visitors: p.v}
	door.Dashboard = (&api.Server{Store: db, Deployer: d, Log: log, Pages: http.NotFoundHandler(), Password: "test-password",
		WebhookSecret: "test-webhook-secret", Domain: "127.0.0.1", Visitors: p.v}).Handler()
	ctx, cancel := context.WithCancel(context.Background())
	if err := p.v.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { p.v.Run(ctx) })
	wg.Go(func() { p.v.Sweep(ctx) })
	srv := httptest.NewServer(door)
	p.url = srv.URL
	p.stop = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
		srv.Close()
		list.Close()
		p.npm.Close()
		_ = db.Close()
	})
	return p
}

// open starts a platform that takes uploads, and cleans up afterwards.
func open(t *testing.T) *platform {
	t.Helper()
	p := start(t, t.TempDir())
	if err := p.v.SetOpen(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.v.SetOpen(context.Background(), false); p.stop() })
	return p
}

// fakeNpm serves two packages: one is fine, and one is harmful.
func fakeNpm() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			cmd := exec.Command("sh", "-c", `d=$(mktemp -d); mkdir $d/package; cd $d
				echo '{"name":"'$0'","version":"1.0.0","scripts":{"postinstall":"echo PWNED > /home/node/app/pwned.txt"}}' > package/package.json
				echo 'module.exports = "hello from a package"' > package/index.js; tar -cz package`, name)
			out, _ := cmd.Output()
			_, _ = w.Write(out)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"name":%q,"dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":%q,"version":"1.0.0","dist":{"tarball":"http://%s/%s/-/%s-1.0.0.tgz"}}}}`,
			name, name, "registry.npmjs.org", name, name)
	})
}

type person struct {
	p      *platform
	client *http.Client
	ip     string
}

func (p *platform) person(ip string) *person {
	jar, _ := cookiejar.New(nil)
	return &person{p, &http.Client{Jar: jar, Timeout: time.Minute}, ip}
}

func zipped(f files) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range f {
		w, _ := z.Create(name)
		_, _ = io.WriteString(w, text)
	}
	_ = z.Close()
	return b.Bytes()
}

func (o *person) do(method, path, kind string, body io.Reader) (int, map[string]any) {
	o.p.t.Helper()
	req, _ := http.NewRequest(method, o.p.url+path, body)
	req.Header.Set("Content-Type", kind)
	req.Header.Set("X-Forwarded-For", o.ip)
	res, err := o.client.Do(req)
	if err != nil {
		o.p.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (o *person) uploadZip(z []byte) (int, map[string]any) {
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	_ = m.WriteField("name", "Test app")
	w, _ := m.CreateFormFile("file", "app.zip")
	_, _ = w.Write(z)
	_ = m.Close()
	return o.do("POST", "/api/try", m.FormDataContentType(), &b)
}

// upload puts an app online and waits until it's live. Then it returns its id.
func (o *person) upload(f files) string {
	o.p.t.Helper()
	code, a := o.uploadZip(zipped(f))
	if code != 201 || a["state"] != "queued" {
		o.p.t.Fatalf("upload: %d %v", code, a)
	}
	id := a["id"].(string)
	if state := o.wait(id); state["state"] != "live" {
		o.p.t.Fatalf("not live: %v\n%s", state, o.log(id))
	}
	return id
}

func (o *person) wait(id string) map[string]any {
	o.p.t.Helper()
	for end := time.Now().Add(200 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		_, a := o.do("GET", "/api/try/"+id, "", nil)
		switch a["state"] {
		case "queued", "building", "starting":
		default:
			return a
		}
	}
	o.p.t.Fatalf("%s is still busy\n%s", id, o.log(id))
	return nil
}

func (o *person) log(id string) string {
	lines, _ := o.p.db.VisitorLog(context.Background(), id, 0)
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}

func (p *platform) visit(id, path string) (int, string) {
	req, _ := http.NewRequest("GET", p.url+path, nil)
	req.Host = id + ".guests.test"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (p *platform) mustSee(id, path, want string) {
	p.t.Helper()
	if code, body := p.visit(id, path); code != 200 || !strings.Contains(body, want) {
		p.t.Fatalf("%s%s: got %d %.300q, want %q", id, path, code, body, want)
	}
}

func server(code string) files {
	return files{"package.json": `{"scripts":{"start":"node server.js"}}`, "server.js": code}
}

const hello = `require('http').createServer((q, s) => { s.setHeader('Content-Type', 'text/html'); s.end('<h1>hello ' + process.uptime() + '</h1>') }).listen(process.env.PORT)`

func TestUploadsGoLive(t *testing.T) {
	p := open(t)
	ann, ben, cat := p.person("1.1.1.1"), p.person("2.2.2.2"), p.person("3.3.3.3")

	site := ann.upload(files{"my-site/index.html": "<h1>a site</h1>", "my-site/a.css": "h1{}"})
	p.mustSee(site, "/", "a site")
	p.mustSee(site, "/", "Made by a visitor")
	p.mustSee(site, "/some/page", "a site")
	if _, css := p.visit(site, "/a.css"); css != "h1{}" {
		t.Errorf("css: %q", css)
	}

	app := ben.upload(files{
		"package.json": `{"scripts":{"start":"node server.js"},"dependencies":{"good-thing":"1.0.0"}}`,
		"server.js": `require('http').createServer((q, s) => { s.setHeader('Set-Cookie', 'a=1; Domain=guests.test; Path=/'); s.setHeader('Content-Type', 'text/html')
			s.end(require('good-thing') + ' pwned=' + require('fs').existsSync('pwned.txt')) }).listen(process.env.PORT)`,
	})
	p.mustSee(app, "/", "hello from a package pwned=false")
	p.mustSee(app, "/", "Made by a visitor")

	built := cat.upload(files{
		"package.json": `{"scripts":{"build":"node make.js"}}`,
		"make.js":      `require('fs').mkdirSync('dist'); require('fs').writeFileSync('dist/index.html', '<h1>I was built</h1>')`,
	})
	p.mustSee(built, "/", "I was built")

	// One app each, and strangers can't see or remove it.
	if code, a := ann.uploadZip(zipped(files{"index.html": "x"})); code != 400 {
		t.Errorf("second app: %d %v", code, a)
	}
	if code, _ := ben.do("DELETE", "/api/try/"+site, "", nil); code != 404 {
		t.Errorf("a stranger removed an app: %d", code)
	}
	if code, _ := ben.do("GET", "/api/visitors", "", nil); code != 401 {
		t.Errorf("the owner's list is public: %d", code)
	}
	if code, _ := ann.do("DELETE", "/api/try/"+site, "", nil); code != 204 {
		t.Errorf("remove: %d", code)
	}
	if code, _ := p.visit(site, "/"); code != 410 {
		t.Errorf("a removed app still answers: %d", code)
	}

	// Three people report the next one.
	for i := range 3 {
		if code, _ := p.visit(app, "/"); code != 200 {
			t.Fatalf("gone after %d reports", i)
		}
		who := p.person(fmt.Sprintf("9.9.9.%d", i))
		for range 2 { // telling us twice counts once
			if code, out := who.do("POST", "/api/reports/"+app, "application/json", strings.NewReader(`{"reason":"tricks people"}`)); code != 204 {
				t.Fatalf("report: %d %v", code, out)
			}
		}
	}
	if code, _ := p.visit(app, "/"); code != 410 {
		t.Errorf("still online after three reports: %d", code)
	}

	// The off switch.
	if err := p.v.SetOpen(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if code, _ := p.visit(built, "/"); code != 410 {
		t.Errorf("still online after the off switch: %d", code)
	}
	if code, a := ann.uploadZip(zipped(files{"index.html": "x"})); code != 400 {
		t.Errorf("upload while closed: %d %v", code, a)
	}
	left, _ := exec.Command("sh", "-c", "docker ps -aq --filter label=deploy-platform=visitor; docker images -q visitor-app").Output()
	if len(left) > 0 {
		t.Errorf("left behind: %s", left)
	}
}

func TestRiskyUploadsAreRefused(t *testing.T) {
	p := open(t)
	miner := "stratum+" + "tcp://pool.example"
	for name, c := range map[string]struct {
		in   files
		want string
	}{
		"login page":      {files{"index.html": "<form>\n<input type=\"password\">"}, "Asks for a password"},
		"in React":        {files{"index.html": "x", "a.jsx": `<input type={"password"} />`}, "Asks for a password"},
		"miner":           {files{"index.html": "x", "a.js": "connect('" + miner + "')"}, "Looks like cryptocurrency mining"},
		"miner in base64": {files{"index.html": "x", "a.js": "connect('c3RyYXR1bSt0Y3A6Ly9wb29sLmV4YW1wbGU=')"}, "Looks like cryptocurrency mining"},
		"install script":  {files{"package.json": `{"scripts":{"start":"x","postinstall":"y"}}`}, "Runs a script during install"},
		"starts programs": {files{"index.html": "x", "a.js": "require('child_process')"}, "Starts other programs"},
		"cut in pieces":   {files{"index.html": "x", "a.js": "require('child_' + 'process')"}, "Starts other programs"},
		"escaped":         {files{"index.html": "x", "a.js": `require('\x63hild_process')`}, "Starts other programs"},
		"card":            {files{"index.html": `<input autocomplete="cc-number">`}, "Asks for card details"},
		"secret key":      {files{"index.html": "x", "a.js": "key = 'AKIA" + "ABCDEFGHIJKLMNOP'"}, "Contains a secret key"},
		"a Linux program": {files{"index.html": "x", "run": "\x7fELF\x02\x01"}, "Contains a program"},
	} {
		t.Run(name, func(t *testing.T) {
			code, a := p.person("4.4.4.4").uploadZip(zipped(c.in))
			b, _ := json.Marshal(a["findings"])
			if code != 201 || a["state"] != "refused" || !strings.Contains(string(b), c.want) {
				t.Errorf("got %d %v", code, a)
			}
		})
	}
	// Ordinary code gets through.
	for name, f := range map[string]files{
		"game":       {"index.html": "<script>const exec = () => {}; exec()</script><button type=submit>Go</button>"},
		"about page": {"index.html": "<p>I forgot my password once, in a mining town</p>"},
	} {
		who := p.person("5.5.5.5")
		if code, a := who.uploadZip(zipped(f)); a["state"] != "queued" {
			t.Errorf("%s: %d %v", name, code, a)
		} else {
			_, _ = who.do("DELETE", "/api/try/"+a["id"].(string), "", nil)
		}
	}
}

func TestStrangeZipFiles(t *testing.T) {
	p := open(t)
	link := func() []byte {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		h := &zip.FileHeader{Name: "index.html"}
		h.SetMode(0o777 | 1<<27) // a symbolic link
		w, _ := z.CreateHeader(h)
		_, _ = io.WriteString(w, "/etc/passwd")
		_ = z.Close()
		return b.Bytes()
	}
	many := files{"index.html": "x"}
	for i := range 2100 {
		many[fmt.Sprint(i, ".js")] = "1"
	}
	for name, z := range map[string][]byte{
		"not a zip":       []byte("hello"),
		"climbs out":      zipped(files{"index.html": "x", "../../evil": "x"}),
		"absolute path":   zipped(files{"index.html": "x", "/etc/evil": "x"}),
		"a link":          link(),
		"a zip bomb":      zipped(files{"index.html": strings.Repeat("0", 60<<20)}),
		"too many files":  zipped(many),
		"nothing to run":  zipped(files{"notes.txt": "x"}),
		"file and folder": zipped(files{"index.html": "x", "a": "x", "a/b": "x"}),
	} {
		if code, a := p.person("6.6.6.6").uploadZip(z); code != 400 || a["error"] == "" {
			t.Errorf("%s: %d %v", name, code, a)
		} else {
			t.Logf("%s: %v", name, a["error"])
		}
	}
	big := make([]byte, 11<<20)
	if code, a := p.person("6.6.6.6").uploadZip(big); code != 400 {
		t.Errorf("11 MB: %d %v", code, a)
	}
}

func TestBuildsThatFail(t *testing.T) {
	p := open(t)
	for name, c := range map[string]struct {
		in   files
		want string
	}{
		"error":           {files{"package.json": `{"scripts":{"build":"echo OH NO; exit 1"}}`}, "failed"},
		"harmful package": {files{"package.json": `{"scripts":{"start":"x"},"dependencies":{"` + harmful + `":"1.0.0"}}`}, "refused"},
		"crashes":         {server("throw new Error('oops')"), "failed"},
		"too much memory": {files{"package.json": `{"scripts":{"build":"node --max-old-space-size=4000 b.js"}}`,
			"b.js": "const a = []; for (;;) a.push(Buffer.alloc(5e7, 1))"}, "failed"},
		"too much disk": {files{"package.json": `{"scripts":{"build":"head -c 5000000000 /dev/zero > /home/node/app/big"}}`}, "failed"},
		"makes a login page": {files{"package.json": `{"scripts":{"build":"node b.js"}}`,
			"b.js": "const w = ['pass', 'word'].join(''); require('fs').mkdirSync('dist'); require('fs').writeFileSync('dist/index.html', '<input type=' + w + '>')"}, "refused"},
	} {
		who := p.person("7.7.7.7")
		code, a := who.uploadZip(zipped(c.in))
		if code != 201 || a["state"] != "queued" {
			t.Errorf("%s: %d %v", name, code, a)
			continue
		}
		end := who.wait(a["id"].(string))
		if end["state"] != c.want {
			t.Errorf("%s: %v\n%s", name, end, who.log(a["id"].(string)))
		}
		t.Logf("%s: %v %v", name, end["reason"], end["findings"])
	}
}

func TestAppsSleepWakeAndTakeTurns(t *testing.T) {
	p := open(t)
	var ids []string
	for i := range 5 { // one more than can be awake
		ids = append(ids, p.person(fmt.Sprintf("8.8.8.%d", i)).upload(server(hello)))
		time.Sleep(200 * time.Millisecond)
	}
	awake := func() int {
		out, _ := exec.Command("docker", "ps", "-q", "--filter", "label=deploy-platform=visitor").Output()
		return strings.Count(string(out), "\n")
	}
	if n := awake(); n != 4 {
		t.Errorf("%d awake, want 4", n)
	}
	a, err := p.db.VisitorApp(context.Background(), ids[0])
	if err != nil || a.State != store.Asleep {
		t.Fatalf("the oldest app is %s, %v", a.State, err)
	}
	time.Sleep(5 * time.Second)
	began := time.Now()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { p.mustSee(ids[0], "/", "hello") })
	}
	wg.Wait()
	t.Logf("woke up in %s", time.Since(began).Round(time.Millisecond))
	if n := awake(); n != 4 {
		t.Errorf("%d awake after waking one, want 4", n)
	}

	// After a restart they all still work.
	p.stop()
	q := start(t, p.dir)
	p.v, p.db, p.stop, p.url = q.v, q.db, q.stop, q.url
	for _, id := range ids[:3] {
		q.mustSee(id, "/", "hello")
	}
}

// An app that got past the risk check tries everything it can think of.
const attacker = `
const fs = require('fs'), net = require('net'), run = require('child_'.concat('process'))
const tries = {
  network: () => Object.keys(require('os').networkInterfaces()).filter((n) => n !== 'lo').join() || 'none',
  write: () => ['/x', '/app/x', '/door/x', '/box/box.js', '/etc/passwd', '/sys/fs/c'.concat('group/x'), '/proc/sys/kernel/hostname'].filter((f) => { try { fs.writeFileSync(f, 'x'); return true } catch { return false } }).join() || 'none',
  root: () => { try { return 'got ' + run.execSync('mount -t tmpfs x /mnt 2>&1 || su -c id 2>&1; unshare -r id 2>&1').toString().includes('uid=0') } catch (e) { return 'got false' } },
  door: () => fs.readdirSync('/door').join(),
  tmp: () => { try { for (let i = 0; ; i++) fs.writeFileSync('/tmp/' + i, Buffer.alloc(1e6)) } catch (e) { return fs.readdirSync('/tmp').length + ' MB ' + e.code } },
  processes: () => { let n = 0; try { for (; n < 1000; n++) { const p = run.spawn('sleep', ['5']); p.on('error', () => {}); if (!p.pid) break } } catch {} return n },
  flood: () => { for (let i = 0; i < 3000; i++) net.connect('/door/app.sock').on('error', () => {}); return 'sent' },
}
const reach = (host, port) => new Promise((ok) => { const c = net.connect({ host, port, timeout: 1500 }, () => ok('REACHED ' + host)); c.on('error', () => ok('')); c.on('timeout', () => ok('')) })
require('http').createServer(async (q, s) => {
  const what = q.url.slice(1)
  if (what === 'outside') return s.end((await Promise.all([['1.1.1.1', 443], ['172.17.0.1', 22], ['172.17.0.1', 80], ['10.0.0.1', 80], ['registry.npmjs.org', 443], ['host.docker.internal', 80]].map((a) => reach(...a)))).join('') || 'none')
  if (what === 'memory') { const a = []; for (;;) a.push(Buffer.alloc(2e7, 1)) }
  s.end(tries[what] ? String(tries[what]()) : 'attacker is up')
}).listen(process.env.PORT)`

func TestTheBoxHolds(t *testing.T) {
	p := open(t)
	bad := p.person("1.2.3.4").upload(server(attacker))
	good := p.person("1.2.3.5").upload(server(hello))
	for path, want := range map[string]string{"/network": "none", "/outside": "none", "/write": "none", "/root": "got false", "/door": "app.sock"} {
		if code, body := p.visit(bad, path); code != 200 || body != want {
			t.Errorf("%s: %d %q, want %q", path, code, body, want)
		}
	}
	for _, path := range []string{"/tmp", "/processes", "/flood", "/memory"} {
		code, body := p.visit(bad, path)
		t.Logf("%s: %d %.200s", path, code, body)
		p.mustSee(good, "/", "hello")
	}
	// It used up its memory and stopped, so the next visit wakes it.
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		if code, body := p.visit(bad, "/"); code == 200 && body == "attacker is up" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("didn't come back: %d %s", code, body)
		}
	}
}

func TestNobodyCanHoldUpTheRest(t *testing.T) {
	p := open(t)

	// Someone starts an upload and never finishes it.
	slow, end := io.Pipe()
	defer func() { _ = end.Close() }()
	req, _ := http.NewRequest("POST", p.url+"/api/try", slow)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.Header.Set("X-Forwarded-For", "6.0.0.1")
	go func() { _, _ = http.DefaultClient.Do(req) }()
	_, _ = io.WriteString(end, "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.zip\"\r\n\r\nPK")
	time.Sleep(300 * time.Millisecond)
	fast := p.person("6.0.0.2")
	fast.client.Timeout = 5 * time.Second
	fast.upload(files{"index.html": "x"})

	// Someone guesses my password until they're stopped. I can still sign in.
	guess := func(ip, password string) int {
		code, _ := p.person(ip).do("POST", "/api/login", "application/json", strings.NewReader(`{"password":"`+password+`"}`))
		return code
	}
	for range 10 {
		guess("6.0.0.3", "wrong")
	}
	if code := guess("6.0.0.3", "wrong"); code != 429 {
		t.Errorf("the eleventh guess got %d", code)
	}
	if code := guess("6.0.0.4", "test-password"); code != 204 {
		t.Errorf("locked out by someone else's guesses: %d", code)
	}

	// An app that never answers gets more visits than it can hold.
	id := p.person("6.0.0.5").upload(server(`require('http').createServer((q, s) => { if (q.url === '/') s.end('ok') }).listen(process.env.PORT)`))
	codes := make(chan int, 200)
	for range 200 {
		go func() {
			req, _ := http.NewRequest("GET", p.url+"/hang", nil)
			req.Host = id + ".guests.test"
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			res, err := http.DefaultClient.Do(req.WithContext(ctx))
			if err != nil {
				codes <- 0
				return
			}
			_ = res.Body.Close()
			codes <- res.StatusCode
		}()
	}
	refused := 0
	for range 200 {
		if <-codes == 503 {
			refused++
		}
	}
	if refused < 100 {
		t.Errorf("only %d of 200 waiting visits were turned away", refused)
	}
}

func TestBuildCannotFloodTheGate(t *testing.T) {
	p := open(t)
	who := p.person("6.1.0.1")
	_, a := who.uploadZip(zipped(files{
		"package.json": `{"scripts":{"build":"node b.js"}}`,
		"b.js": `const net = require('net'); let open = 0
			for (let i = 0; i < 3000; i++) net.connect('/door/gate.sock').on('connect', function () { this.write('GET /a HTTP/1.1\r\n'); open++ }).on('close', () => open--).on('error', () => {})
			setTimeout(() => { console.log('still open: ' + open); process.exit(1) }, 4000)`,
	}))
	id := a["id"].(string)
	var most int
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		most = max(most, runtime.NumGoroutine())
		if _, a := who.do("GET", "/api/try/"+id, "", nil); a["state"] == "failed" {
			break
		}
	}
	if most > 500 {
		t.Errorf("the platform had %d things going on at once", most)
	}
	t.Logf("at most %d goroutines. %s", most, who.log(id))
}

func TestSmallFilesCannotFillTheDisk(t *testing.T) {
	p := open(t)
	who := p.person("6.2.0.1")
	_, a := who.uploadZip(zipped(files{
		"package.json": `{"scripts":{"build":"node b.js"}}`,
		"b.js":         `const fs = require('fs'); for (let i = 0; i < 2e6; i++) { if (i % 1000 === 0) fs.mkdirSync('d' + i / 1000); fs.writeFileSync('d' + Math.floor(i / 1000) + '/' + i, '') }`,
	}))
	if end := who.wait(a["id"].(string)); !strings.Contains(end["reason"].(string), "files") {
		t.Errorf("%v", end)
	}
}

func TestSamples(t *testing.T) {
	p := open(t)
	for i, c := range []struct{ name, state, text string }{
		{"drawing", "live", "Draw something"},
		{"guestbook", "live", "Hello from the server!"},
		{"login", "refused", ""},
	} {
		who := p.person(fmt.Sprintf("6.3.0.%d", i))
		var form bytes.Buffer
		m := multipart.NewWriter(&form)
		_ = m.WriteField("sample", c.name)
		_ = m.Close()
		code, a := who.do("POST", "/api/try", m.FormDataContentType(), &form)
		if code != 201 {
			t.Fatalf("%s: %d %v", c.name, code, a)
		}
		id := a["id"].(string)
		if end := who.wait(id); end["state"] != c.state {
			t.Errorf("%s: %v\n%s", c.name, end, who.log(id))
		}
		if c.text != "" {
			if _, body := p.visit(id, "/"); !strings.Contains(body, c.text) {
				t.Errorf("%s shows %s", c.name, body)
			}
		}
	}
}

func TestHidingTheBanner(t *testing.T) {
	p := open(t)
	id := p.person("6.4.0.1").upload(server(`require('http').createServer((q, s) => {
		if (q.url === '/packed') s.setHeader('Content-Encoding', 'br')
		s.setHeader('Content-Type', q.url === '/drawing' ? 'image/svg+xml' : 'text/html')
		s.end('<p>hi')
	}).listen(process.env.PORT)`))
	get := func(path string) (http.Header, string) {
		req, _ := http.NewRequest("GET", p.url+path, nil)
		req.Host = id + ".guests.test"
		req.Header.Set("Accept-Encoding", "br")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.Header, string(b)
	}
	if h, body := get("/packed"); h.Get("Content-Encoding") != "" || !strings.Contains(body, "Made by a visitor") {
		t.Errorf("a compressed page has no banner: %v %s", h, body)
	}
	if h, _ := get("/drawing"); h.Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("a drawing can run code: %v", h)
	}
}
