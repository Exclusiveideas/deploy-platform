// Package router is the front door. It looks at the address a visitor asked for
// and passes the request to the right app.
package router

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync/atomic"

	"deploy-platform/internal/store"
)

// Visitors looks after the addresses we give to visitors' apps.
type Visitors interface {
	Handles(domain string) bool               // is it in the part we give to visitors?
	Ours(r *http.Request, domain string) bool // is there an app right now?
	Serve(w http.ResponseWriter, r *http.Request, domain string)
}

type app struct {
	address string // empty when nothing is live yet
	preview bool
}

type Router struct {
	Store     *store.Store
	Log       *slog.Logger
	Domain    string       // our own dashboard's address
	Dashboard http.Handler // answers for Domain
	Visitors  Visitors     // answers for visitors' apps, or nil

	// addresses maps each project's domain to its live app. A switch replaces
	// the whole map at once, so every request sees either the old or the new one.
	addresses atomic.Pointer[map[string]app]
}

// Reload reads which version of each project is live.
func (r *Router) Reload(ctx context.Context) error {
	projects, err := r.Store.Projects(ctx)
	if err != nil {
		return err
	}
	next := map[string]app{}
	for _, p := range projects {
		next[p.Domain] = app{preview: p.Pull > 0}
		if p.Live == 0 {
			continue
		}
		v, err := r.Store.Version(ctx, p.Live)
		if err != nil {
			return err
		}
		next[p.Domain] = app{v.Address, p.Pull > 0}
	}
	r.addresses.Store(&next)
	return nil
}

func (r *Router) lookup(domain string) (found app, known bool) {
	if m := r.addresses.Load(); m != nil {
		found, known = (*m)[domain]
	}
	return found, known
}

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	domain := strings.ToLower(req.Host)
	if host, _, err := net.SplitHostPort(domain); err == nil {
		domain = host
	}
	// Caddy asks this before it gets a certificate, so nobody can make us
	// request certificates for addresses that aren't ours.
	if req.URL.Path == "/internal/is-ours" && domain != r.Domain {
		if _, known := r.lookup(domain); !known && (r.Visitors == nil || !r.Visitors.Handles(domain)) {
			asked := req.URL.Query().Get("domain")
			if _, ours := r.lookup(asked); !ours && asked != r.Domain && (r.Visitors == nil || !r.Visitors.Ours(req, asked)) {
				http.Error(w, "no", http.StatusNotFound)
			}
			return
		}
	}
	if domain == r.Domain {
		r.Dashboard.ServeHTTP(w, req)
		return
	}
	if r.Visitors != nil && r.Visitors.Handles(domain) {
		r.Visitors.Serve(w, req, domain)
		return
	}
	found, known := r.lookup(domain)
	switch {
	case !known:
		page(w, http.StatusNotFound, "There is nothing at this address")
	case found.address == "":
		page(w, http.StatusServiceUnavailable, "This site is being set up. Try again in a minute")
	default:
		if found.preview {
			w.Header().Set("X-Robots-Tag", "noindex") // search engines should only find the real site
		}
		r.proxy(found.address).ServeHTTP(w, req)
	}
}

func (r *Router) proxy(address string) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", address
			// Only Caddy can reach us, so what it says about the visitor is true.
			for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				p.Out.Header[h] = p.In.Header[h]
			}
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			if req.Context().Err() == nil {
				r.Log.Warn("app didn't answer", "domain", req.Host, "error", err)
			}
			page(w, http.StatusBadGateway, "This site isn't answering right now. Try again in a minute")
		},
	}
}

// page is what visitors see when there's no app to show them. It looks like a
// road sign, as the rest of the platform does, and needs no other files.
func page(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	colours := "#ff8a1f;color:#17201b" // orange: something is being worked on
	if status == http.StatusNotFound {
		colours = "#006b45;color:#fff"
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>%s</title>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#eff1ed;font:700 clamp(24px,4vw,40px)/1.2 Overpass,"Helvetica Neue",Arial,sans-serif}
p{box-sizing:border-box;width:min(640px,100vw - 32px);margin:0;padding:6px;border-radius:16px;background:%s}
span{display:block;padding:48px 40px;border:3px solid;border-radius:11px}
@media(prefers-color-scheme:dark){body{background:#181c1a}}
</style>
<p><span>%s.</span></p>
</html>
`, http.StatusText(status), colours, text)
}
