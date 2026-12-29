// Package router is the front door. It looks at the address a visitor asked for
// and passes the request to the right app.
package router

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync/atomic"

	"deploy-platform/internal/store"
)

type Router struct {
	Store     *store.Store
	Log       *slog.Logger
	Domain    string       // our own dashboard's address
	Dashboard http.Handler // answers for Domain

	// addresses maps each project's domain to its live app. A switch replaces
	// the whole map at once, so every request sees either the old or the new one.
	addresses atomic.Pointer[map[string]string]
}

// Reload reads which version of each project is live.
func (r *Router) Reload(ctx context.Context) error {
	projects, err := r.Store.Projects(ctx)
	if err != nil {
		return err
	}
	next := map[string]string{}
	for _, p := range projects {
		next[p.Domain] = "" // known, but with nothing live yet
		if p.Live == 0 {
			continue
		}
		v, err := r.Store.Version(ctx, p.Live)
		if err != nil {
			return err
		}
		next[p.Domain] = v.Address
	}
	r.addresses.Store(&next)
	return nil
}

func (r *Router) lookup(domain string) (address string, known bool) {
	if m := r.addresses.Load(); m != nil {
		address, known = (*m)[domain]
	}
	return address, known
}

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	domain := strings.ToLower(req.Host)
	if host, _, err := net.SplitHostPort(domain); err == nil {
		domain = host
	}
	// Caddy asks this before it gets a certificate, so nobody can make us
	// request certificates for addresses that aren't ours.
	if req.URL.Path == "/internal/is-ours" && domain != r.Domain {
		if _, known := r.lookup(domain); !known {
			asked := req.URL.Query().Get("domain")
			if _, ours := r.lookup(asked); !ours && asked != r.Domain {
				http.Error(w, "no", http.StatusNotFound)
			}
			return
		}
	}
	if domain == r.Domain {
		r.Dashboard.ServeHTTP(w, req)
		return
	}
	address, known := r.lookup(domain)
	switch {
	case !known:
		page(w, http.StatusNotFound, "There is nothing at this address")
	case address == "":
		page(w, http.StatusServiceUnavailable, "This site is being set up. Try again in a minute")
	default:
		r.proxy(address).ServeHTTP(w, req)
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

func page(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!doctype html><meta name="viewport" content="width=device-width"><title>` + http.StatusText(status) +
		`</title><p style="font:18px/1.5 system-ui;max-width:32em;margin:20vh auto;padding:0 16px">` + text + `.</p>`))
}
