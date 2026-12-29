package visitors

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"deploy-platform/internal/store"
)

// Ours says whether an address belongs to an app that's online.
func (s *Service) Ours(r *http.Request, domain string) bool {
	id, ok := s.id(domain)
	if !ok {
		return false
	}
	a, err := s.Store.VisitorApp(r.Context(), id)
	return err == nil && isActive(a.State)
}

// Handles says whether an address is in the part we give to visitors.
func (s *Service) Handles(domain string) bool {
	_, ok := s.id(domain)
	return ok
}

func (s *Service) id(domain string) (string, bool) {
	if s == nil || s.Domain == "" {
		return "", false
	}
	id, ok := strings.CutSuffix(domain, "."+s.Domain)
	return id, ok && id != "" && !strings.Contains(id, ".")
}

// Serve answers a request for a visitor's app.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, domain string) {
	s.init()
	id, _ := s.id(domain)
	a, err := s.Store.VisitorApp(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		page(w, http.StatusNotFound, "There is nothing at this address", "Check the link.")
		return
	}
	if err != nil {
		page(w, http.StatusInternalServerError, "Something went wrong", "Try again in a minute.")
		return
	}
	s.mu.Lock()
	one := s.apps[id]
	s.mu.Unlock()
	if one == nil || a.State != store.Live && a.State != store.Asleep {
		if isActive(a.State) {
			page(w, http.StatusServiceUnavailable, "This app is almost ready", "Open the page again in a minute.")
			return
		}
		page(w, http.StatusGone, "This app is no longer here", "Visitors' apps stay online for an hour, and up to a day when there is room.")
		return
	}
	s.mu.Lock()
	full, spent := one.visits >= maxVisits, one.sent > maxSent
	if !full {
		one.visits++
	}
	s.mu.Unlock()
	if full {
		w.Header().Set("Retry-After", "5")
		page(w, http.StatusServiceUnavailable, "This app is very busy", "Open the page again in a few seconds.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	b := &bannered{ResponseWriter: w, banner: s.banner(id), wanted: r.Method == http.MethodGet}
	defer func() {
		b.finish()
		s.mu.Lock()
		one.visits--
		one.sent += b.sent
		s.mu.Unlock()
	}()
	if spent {
		page(w, http.StatusTooManyRequests, "This app has used up its traffic", "Each app can send 2 GB while it's here.")
		return
	}
	if one.site != nil {
		r.Header.Del("Range") // the banner would end up in the wrong place
		one.site.ServeHTTP(b, r)
		return
	}
	done, err := s.use(r.Context(), one, id, s.Boxes.wake)
	if err != nil {
		if !errors.Is(err, errBusy) {
			s.Log.Error("wake visitor app", "app", id, "error", err)
		}
		w.Header().Set("Retry-After", "10")
		page(w, http.StatusServiceUnavailable, "This app is waiting for a free place", "Other visitors' apps are using the server. Open the page again in a few seconds.")
		return
	}
	defer done()
	// Nobody can keep an app awake with one endless request.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	one.proxy.ServeHTTP(b, r)
}

// bannered adds the banner to the end of each web page an app sends.
type bannered struct {
	http.ResponseWriter
	banner       string
	wanted, html bool
	started      bool
	sent         int64
}

var webPage = regexp.MustCompile(`(?i)^\s*(text/html|application/xhtml)`)

var picture = regexp.MustCompile(`(?i)^[^;]*xml`)

var cookieDomain = regexp.MustCompile(`(?i);\s*domain=[^;]*`)

func (b *bannered) WriteHeader(status int) {
	if b.started {
		return
	}
	h := b.Header()
	if status < 200 { // an early answer, and the real one is still to come
		b.ResponseWriter.WriteHeader(status)
		return
	}
	b.started = true
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	// One visitor's app can't set cookies for the others.
	for i, c := range h["Set-Cookie"] {
		h["Set-Cookie"][i] = cookieDomain.ReplaceAllString(c, "")
	}
	b.html = b.wanted && status != http.StatusNotModified && status != http.StatusNoContent &&
		webPage.MatchString(h.Get("Content-Type"))
	if picture.MatchString(h.Get("Content-Type")) {
		h.Set("Content-Security-Policy", "sandbox") // a drawing can hold a whole page, without the banner
	}
	if b.html {
		h.Del("Content-Encoding") // we never ask for a compressed page
		h.Del("Content-Length")
		h.Del("Etag")
		h.Del("Last-Modified")
		h.Del("Content-Security-Policy") // it could hide the banner
	}
	b.ResponseWriter.WriteHeader(status)
}

func (b *bannered) Write(p []byte) (int, error) {
	if !b.started {
		if b.Header().Get("Content-Type") == "" {
			b.Header().Set("Content-Type", http.DetectContentType(p))
		}
		b.WriteHeader(http.StatusOK)
	}
	n, err := b.ResponseWriter.Write(p)
	b.sent += int64(n)
	return n, err
}

// Unwrap lets the proxy reach the real connection, for streaming and WebSockets.
func (b *bannered) Unwrap() http.ResponseWriter { return b.ResponseWriter }

func (b *bannered) finish() {
	if b.html {
		_, _ = io.WriteString(b.ResponseWriter, b.banner)
	}
}

// banner tells people that the app isn't mine. Its style can't leak in or out,
// because it lives in a page of its own (an iframe).
func (s *Service) banner(id string) string {
	report := s.Home + "/report/" + id
	inside := `<!doctype html><meta name="color-scheme" content="light"><style>body{margin:0;height:32px;display:flex;gap:12px;align-items:center;justify-content:center;font:13px system-ui,sans-serif;background:#fff;color:#111}a{color:#123fe0}</style>` +
		`Made by a visitor. Don't enter private details. <a target="_blank" rel="noopener" href="` + html.EscapeString(report) + `">Report</a>`
	return fmt.Sprintf(`<iframe title="About this app" sandbox="allow-popups allow-popups-to-escape-sandbox" srcdoc="%s" style="all:initial;position:fixed;left:0;right:0;bottom:0;width:100%%;height:32px;border:0;border-top:1px solid #111;z-index:2147483647"></iframe>`,
		html.EscapeString(inside))
}

// site serves a website's files. Unknown paths get index.html, so apps that
// handle their own addresses in the browser work too.
func site(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "only files here", http.StatusMethodNotAllowed)
			return
		}
		root, err := os.OpenRoot(dir) // no path can lead outside this folder
		if err != nil {
			page(w, http.StatusGone, "This app is no longer here", "Its time was up.")
			return
		}
		defer root.Close()
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		for _, try := range []string{name, path.Join(name, "index.html"), name + ".html", "index.html"} {
			if try == "" {
				continue
			}
			f, err := root.Open(try)
			if err != nil {
				continue
			}
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() {
				_ = f.Close()
				continue
			}
			defer f.Close()
			http.ServeContent(w, r, try, info.ModTime(), f)
			return
		}
		page(w, http.StatusNotFound, "There is nothing at this address", "Check the link.")
	})
}

func page(w http.ResponseWriter, status int, title, text string) {
	var b bytes.Buffer
	fmt.Fprintf(&b, `<!doctype html><meta name="viewport" content="width=device-width"><title>%s</title><div style="font:18px/1.5 system-ui;max-width:32em;margin:20vh auto;padding:0 16px"><h1 style="font-size:26px">%s</h1><p>%s</p></div>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(text))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}
