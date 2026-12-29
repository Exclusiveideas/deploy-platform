package visitors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// gate lets a build download packages from npm, and do nothing else. Before each
// package it asks a public list whether that version is known to be harmful.
type gate struct {
	npm, badList string
	known        *sync.Map // answers we already have, shared by all builds

	left atomic.Int64 // bytes this build may still download
	mu   sync.Mutex
	bad  string // the harmful package we refused
}

const maxDownload = 400 << 20

// fewCalls accepts a limited number of calls at once. A build that makes more
// only has to wait, and npm makes about fifteen.
type fewCalls struct {
	net.Listener
	free chan struct{}
}

func (l fewCalls) Accept() (net.Conn, error) {
	l.free <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.free
		return nil, err
	}
	return &oneCall{Conn: c, free: l.free}, nil
}

type oneCall struct {
	net.Conn
	free chan struct{}
	once sync.Once
}

func (c *oneCall) Close() error {
	c.once.Do(func() { <-c.free })
	return c.Conn.Close()
}

var (
	aboutPackage = regexp.MustCompile(`^/(@[a-zA-Z0-9._~-]+(/|%2[fF]))?[a-zA-Z0-9._~-]+$`)
	aPackage     = regexp.MustCompile(`^/((?:@[a-zA-Z0-9._~-]+/)?([a-zA-Z0-9._~-]+))/-/([a-zA-Z0-9._~-]+)-(\d+\.\d+\.\d+[a-zA-Z0-9.+-]*)\.tgz$`)
	outside      = &http.Client{Timeout: 90 * time.Second}
)

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	plain, err := url.PathUnescape(path)
	if r.Method != http.MethodGet || err != nil || strings.Contains(plain, "..") {
		http.Error(w, "only packages", http.StatusForbidden)
		return
	}
	if m := aPackage.FindStringSubmatch(plain); m != nil && m[2] == m[3] {
		harmful, err := g.isHarmful(r.Context(), m[1], m[4])
		if err != nil {
			http.Error(w, "couldn't check this package", http.StatusBadGateway)
			return
		}
		if harmful {
			g.mu.Lock()
			g.bad = m[1] + " " + m[4]
			g.mu.Unlock()
			http.Error(w, "this package is known to be harmful", http.StatusForbidden)
			return
		}
	} else if !aboutPackage.MatchString(path) {
		http.Error(w, "only packages", http.StatusForbidden)
		return
	}
	// Nothing from the box goes along except which package it wants.
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, g.npm+path, nil)
	if err != nil {
		http.Error(w, "only packages", http.StatusForbidden)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/vnd.npm.install-v1+json") {
		req.Header.Set("Accept", "application/vnd.npm.install-v1+json")
	}
	res, err := outside.Do(req)
	if err != nil {
		http.Error(w, "npm didn't answer", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.WriteHeader(res.StatusCode)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if g.left.Add(int64(-n)) < 0 {
			panic(http.ErrAbortHandler) // cuts the connection, so npm notices
		}
		if _, werr := w.Write(buf[:n]); werr != nil || err == io.EOF {
			return
		}
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

// isHarmful looks a package up in OSV, which includes the malicious packages
// that the OpenSSF collects. Their ids start with MAL.
func (g *gate) isHarmful(ctx context.Context, name, version string) (bool, error) {
	key := name + "@" + version
	if v, ok := g.known.Load(key); ok {
		return v.(bool), nil
	}
	ask, err := json.Marshal(map[string]any{"queries": []any{map[string]any{
		"version": version, "package": map[string]string{"name": name, "ecosystem": "npm"}}}})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.badList, bytes.NewReader(ask))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := outside.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var answer struct {
		Results []struct {
			Vulns []struct{ ID string }
		}
	}
	if res.StatusCode != http.StatusOK {
		return false, fmt.Errorf("the list of harmful packages answered %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&answer); err != nil {
		return false, err
	}
	harmful := false
	for _, r := range answer.Results {
		for _, v := range r.Vulns {
			harmful = harmful || strings.HasPrefix(v.ID, "MAL-")
		}
	}
	g.known.Store(key, harmful)
	return harmful, nil
}
