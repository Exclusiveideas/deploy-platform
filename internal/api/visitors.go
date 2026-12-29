package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"deploy-platform/internal/store"
	"deploy-platform/internal/visitors"
)

// These are the only things someone who isn't signed in can do.
func (s *Server) visitorRoutes(mux *http.ServeMux, private func(string, func(http.ResponseWriter, *http.Request) error)) {
	public := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				s.fail(w, r, err)
			}
		})
	}
	public("GET /api/try", s.tryStatus)
	public("POST /api/try", s.tryUpload)
	public("GET /api/try/{id}", s.tryShow)
	public("GET /api/try/{id}/logs", s.tryLogs)
	public("DELETE /api/try/{id}", s.tryRemove)
	public("GET /api/reports/{id}", s.reportShow)
	public("POST /api/reports/{id}", s.report)

	private("GET /api/visitors", s.listVisitors)
	private("PUT /api/visitors/open", s.openVisitors)
	private("DELETE /api/visitors/{id}", s.removeVisitor)
}

const visitorCookie = "visitor"

// visitor returns the random number that tells one visitor from another.
func visitor(r *http.Request) string {
	c, err := r.Cookie(visitorCookie)
	if err != nil || len(c.Value) != 26 {
		return ""
	}
	return c.Value
}

// origin scrambles the visitor's IP address. We only need to know whether two
// uploads come from the same place, not which place.
func (s *Server) origin(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	// Only Caddy can reach us, and it puts the real address last.
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		ip = strings.TrimSpace(f[strings.LastIndex(f, ",")+1:])
	}
	// One home or office with IPv6 has billions of addresses that share a start.
	if a := net.ParseIP(ip); a != nil && a.To4() == nil {
		ip = a.Mask(net.CIDRMask(64, 128)).String()
	}
	m := hmac.New(sha256.New, []byte(s.WebhookSecret))
	m.Write([]byte("visitor from " + ip))
	return hex.EncodeToString(m.Sum(nil))[:24]
}

// shown is an app as its owner sees it.
type shown struct {
	store.VisitorApp
	URL    string `json:"url"`    // empty until it's online
	Ahead  int    `json:"ahead"`  // apps before it in the queue
	SureTo int64  `json:"sureTo"` // it stays at least until then
	EndsAt int64  `json:"endsAt"` // and never longer than this
}

func (s *Server) show(r *http.Request, a store.VisitorApp) (shown, error) {
	out := shown{VisitorApp: a}
	out.SureTo, out.EndsAt = visitors.Times(a)
	var err error
	switch a.State {
	case store.Queued:
		out.Ahead, err = s.Visitors.Ahead(r.Context(), a.ID)
	case store.Live, store.Asleep:
		out.URL = s.Visitors.URL(a.ID)
	}
	return out, err
}

// mine finds an app, but only for the visitor who uploaded it.
func (s *Server) mine(r *http.Request) (store.VisitorApp, error) {
	a, err := s.Store.VisitorApp(r.Context(), r.PathValue("id"))
	if err == nil && (visitor(r) == "" || a.Visitor != visitor(r)) {
		return a, store.ErrNotFound
	}
	return a, err
}

func (s *Server) tryStatus(w http.ResponseWriter, r *http.Request) error {
	open, err := s.Visitors.Open(r.Context())
	if err != nil {
		return err
	}
	var last *shown
	if me := visitor(r); me != "" {
		apps, err := s.Store.VisitorApps(r.Context())
		if err != nil {
			return err
		}
		for _, a := range apps {
			if a.Visitor == me {
				one, err := s.show(r, a)
				if err != nil {
					return err
				}
				last = &one
			}
		}
	}
	reply(w, http.StatusOK, map[string]any{"open": open, "app": last})
	return nil
}

func (s *Server) tryUpload(w http.ResponseWriter, r *http.Request) error {
	from := s.origin(r)
	if !s.tries.allow("upload "+from, 20) {
		return userError("You've tried many times. Wait an hour")
	}
	// Enough time for 10 MB on a slow phone.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20+64<<10)
	form, err := r.MultipartReader()
	if err != nil {
		return userError("I couldn't read that upload")
	}
	me := visitor(r)
	if me == "" {
		me = rand.Text()
	}
	// The fields arrive in the order the page sends them, with the file last, so
	// we never keep a whole upload in memory.
	var name, link string
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return userError("The upload stopped halfway, or the file is larger than 10 MB")
		}
		if part.FormName() == "file" {
			if name == "" {
				name = strings.TrimSuffix(part.FileName(), ".zip")
			}
			return s.accept(w, r, me, from, name, "", part)
		}
		text, err := io.ReadAll(io.LimitReader(part, 500))
		if err != nil {
			return userError("I couldn't read that upload")
		}
		switch part.FormName() {
		case "name":
			name = string(text)
		case "link":
			link = strings.TrimSpace(string(text))
		}
	}
	if link == "" {
		return userError("Choose a zip file or paste a GitHub link")
	}
	if name == "" {
		name = strings.TrimSuffix(strings.TrimSuffix(link, "/"), ".git")
		name = name[strings.LastIndex(name, "/")+1:]
	}
	return s.accept(w, r, me, from, name, link, nil)
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request, me, from, name, link string, file io.Reader) error {
	a, err := s.Visitors.Upload(r.Context(), me, from, tidy(name, 40), link, file)
	var no visitors.Refusal
	if errors.As(err, &no) {
		return userError(no.Text)
	}
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: visitorCookie, Value: me, Path: "/api/", MaxAge: int((7 * 24 * time.Hour).Seconds()),
		HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	one, err := s.show(r, a)
	if err != nil {
		return err
	}
	reply(w, http.StatusCreated, one)
	return nil
}

// tidy makes a visitor's text safe to show in one line.
func tidy(text string, longest int) string {
	text = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(text, ""), func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}), " ")
	for utf8.RuneCountInString(text) > longest {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	if text == "" {
		return "My app"
	}
	return text
}

func (s *Server) tryShow(w http.ResponseWriter, r *http.Request) error {
	a, err := s.mine(r)
	if err != nil {
		return err
	}
	one, err := s.show(r, a)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, one)
	return nil
}

func (s *Server) tryLogs(w http.ResponseWriter, r *http.Request) error {
	a, err := s.mine(r)
	if err != nil {
		return err
	}
	stream(w, r, func(after int64) ([]store.LogLine, bool, error) {
		now, err := s.Store.VisitorApp(r.Context(), a.ID)
		if err != nil {
			return nil, false, err
		}
		lines, err := s.Store.VisitorLog(r.Context(), a.ID, after)
		return lines, now.State != store.Queued && now.State != store.Building && now.State != store.Starting, err
	})
	return nil
}

func (s *Server) tryRemove(w http.ResponseWriter, r *http.Request) error {
	a, err := s.mine(r)
	if err != nil {
		return err
	}
	if err := s.Visitors.Remove(r.Context(), a.ID, "You removed it"); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// reportShow tells someone who wants to report an app which one it is.
func (s *Server) reportShow(w http.ResponseWriter, r *http.Request) error {
	a, err := s.Store.VisitorApp(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"name": a.Name, "online": a.State == store.Live || a.State == store.Asleep})
	return nil
}

var reportReasons = map[string]bool{"tricks people": true, "asks for private details": true, "offensive": true, "something else": true}

func (s *Server) report(w http.ResponseWriter, r *http.Request) error {
	from := s.origin(r)
	if !s.tries.allow("report "+from, 10) {
		return userError("Thank you. You've sent enough reports for now")
	}
	var in struct{ Reason, Note string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if !reportReasons[in.Reason] {
		return userError("Choose a reason")
	}
	note := ""
	if strings.TrimSpace(in.Note) != "" {
		note = tidy(in.Note, 500)
	}
	if err := s.Visitors.Report(r.Context(), r.PathValue("id"), from, in.Reason, note); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listVisitors(w http.ResponseWriter, r *http.Request) error {
	open, err := s.Visitors.Open(r.Context())
	if err != nil {
		return err
	}
	apps, err := s.Store.VisitorApps(r.Context())
	if err != nil {
		return err
	}
	type row struct {
		shown
		Complaints []store.ReportRow `json:"complaints"`
	}
	list := []row{}
	for i := len(apps) - 1; i >= 0; i-- { // newest first
		one, err := s.show(r, apps[i])
		if err != nil {
			return err
		}
		reports := []store.ReportRow{}
		if one.Reports > 0 {
			if reports, err = s.Store.Reports(r.Context(), one.ID); err != nil {
				return err
			}
		}
		list = append(list, row{one, reports})
	}
	reply(w, http.StatusOK, map[string]any{"open": open, "apps": list})
	return nil
}

func (s *Server) openVisitors(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Open bool }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := s.Visitors.SetOpen(r.Context(), in.Open); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) removeVisitor(w http.ResponseWriter, r *http.Request) error {
	if err := s.Visitors.Remove(r.Context(), r.PathValue("id"), "Taken offline by the owner of this server"); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// limits counts what each place on the internet did in the last hour or so.
type limits struct {
	mu    sync.Mutex
	start time.Time
	used  map[string]int
}

func (l *limits) allow(what string, most int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used == nil || time.Since(l.start) > time.Hour {
		l.start, l.used = time.Now(), map[string]int{}
	}
	l.used[what]++
	return l.used[what] <= most
}
