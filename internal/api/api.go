// Package api answers the dashboard and listens for pushes from GitHub.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"deploy-platform/internal/deploy"
	"deploy-platform/internal/store"
	"deploy-platform/internal/visitors"
)

type Server struct {
	Store         *store.Store
	Deployer      *deploy.Deployer
	Log           *slog.Logger
	Pages         http.Handler
	Password      string // signs you in to the dashboard
	WebhookSecret string // proves that a push really comes from GitHub
	Domain        string // the dashboard's own address
	AppsDomain    string // projects get name.AppsDomain unless you choose another
	Secure        bool   // we're behind HTTPS
	AnyRepo       bool   // for tests: allow repositories outside GitHub

	// Visitors runs the apps that visitors upload. It's nil when that's not set up.
	Visitors *visitors.Service

	logins limits // each minute
	tries  limits // each hour
}

func (s *Server) Handler() http.Handler {
	s.logins.every, s.tries.every = time.Minute, time.Hour
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hooks/github", s.hook)
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	private := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.signedIn(r) {
				problem(w, http.StatusUnauthorized, "Sign in first")
				return
			}
			if err := h(w, r); err != nil {
				s.fail(w, r, err)
			}
		})
	}
	private("GET /api/projects", s.listProjects)
	private("POST /api/projects", s.addProject)
	private("GET /api/projects/{name}", s.showProject)
	private("DELETE /api/projects/{name}", s.deleteProject)
	private("PUT /api/projects/{name}/env", s.setEnv)
	private("PUT /api/projects/{name}/preview-env", s.setPreviewEnv)
	private("POST /api/projects/{name}/deploy", s.deploy)
	private("POST /api/projects/{name}/rollback", s.rollBack)
	private("GET /api/projects/{name}/output", s.output)
	private("GET /api/versions/{id}/logs", s.logs)
	if s.Visitors != nil {
		s.visitorRoutes(mux, private)
	}
	mux.Handle("/", s.Pages)
	// Apps live next to us on subdomains, which browsers treat as the same site.
	// This refuses changes sent by any page that isn't our own dashboard.
	return http.NewCrossOriginProtection().Handler(mux)
}

// userError is a problem the person can fix, so we show them the text.
type userError string

func (e userError) Error() string { return string(e) }

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var u userError
	switch {
	case errors.As(err, &u):
		problem(w, http.StatusBadRequest, u.Error())
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "Not found")
	case errors.Is(err, deploy.ErrCantRollBack):
		problem(w, http.StatusConflict, "This version can't be brought back")
	case errors.Is(err, deploy.ErrBuilding):
		problem(w, http.StatusConflict, "Wait for the build to finish first")
	case r.Context().Err() != nil: // they left
	default:
		s.Log.Error("request failed", "path", r.URL.Path, "error", err)
		problem(w, http.StatusInternalServerError, "Something went wrong on the server")
	}
}

func problem(w http.ResponseWriter, status int, text string) {
	reply(w, status, map[string]string{"error": text})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func read(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return userError("I couldn't read that request")
	}
	return nil
}

type version struct {
	store.Version
	CanRollBack bool `json:"canRollBack"`
}

// recent returns a project's newest versions, and always the one that's live.
func (s *Server) recent(ctx context.Context, p store.Project, limit int) ([]version, error) {
	found, err := s.Store.Recent(ctx, p.ID, limit)
	if err != nil {
		return nil, err
	}
	if p.Live != 0 && !slices.ContainsFunc(found, func(v store.Version) bool { return v.ID == p.Live }) {
		live, err := s.Store.Version(ctx, p.Live)
		if err != nil {
			return nil, err
		}
		found = append(found, live)
	}
	list := []version{}
	for _, v := range found {
		list = append(list, version{v, v.Image != "" && (v.State == store.Old || v.State == store.Crashed)})
	}
	return list, nil
}

type row struct {
	store.Project
	Versions []version `json:"versions"`
}

func (s *Server) rows(ctx context.Context, projects []store.Project, limit int) ([]row, error) {
	list := []row{}
	for _, p := range projects {
		recent, err := s.recent(ctx, p, limit)
		if err != nil {
			return nil, err
		}
		list = append(list, row{p, recent})
	}
	return list, nil
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) error {
	projects, err := s.Store.Projects(r.Context())
	if err != nil {
		return err
	}
	projects = slices.DeleteFunc(projects, func(p store.Project) bool { return p.Pull > 0 })
	list, err := s.rows(r.Context(), projects, 12)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"projects": list, "appsDomain": s.AppsDomain})
	return nil
}

var (
	goodName   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,28}[a-z0-9]$`)
	goodRepo   = regexp.MustCompile(`^https://github\.com/[\w.-]+/[\w.-]+$`)
	goodBranch = regexp.MustCompile(`^[\w][\w./-]{0,99}$`)
	goodDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`)
	goodKey    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func checkEnv(env map[string]string) error {
	for k, v := range env {
		if !goodKey.MatchString(k) {
			return userError(fmt.Sprintf("%q isn't a valid setting name", k))
		}
		if strings.ContainsAny(v, "\r\n") {
			return userError(k + " can't contain a line break")
		}
	}
	return nil
}

func (s *Server) addProject(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name, Repo, Branch, Domain, HealthPath string
		Port                                   int
		Env                                    map[string]string
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	p := store.Project{Name: in.Name, Repo: strings.TrimSuffix(strings.TrimSuffix(in.Repo, "/"), ".git"), Branch: in.Branch,
		Domain: strings.ToLower(in.Domain), Port: in.Port, HealthPath: in.HealthPath, Env: in.Env}
	if p.Branch == "" {
		p.Branch = "main"
	}
	if p.Port == 0 {
		p.Port = 3000
	}
	if p.HealthPath == "" {
		p.HealthPath = "/"
	}
	if p.Domain == "" {
		p.Domain = p.Name + "." + s.AppsDomain
	}
	switch {
	case !goodName.MatchString(p.Name):
		return userError("The name needs 2 to 30 small letters, numbers or dashes, and must start with a letter")
	case !s.AnyRepo && !goodRepo.MatchString(p.Repo):
		return userError("The repository should look like https://github.com/you/project")
	case !goodBranch.MatchString(p.Branch):
		return userError("That branch name isn't valid")
	case p.Port < 1024 || p.Port > 65535:
		return userError("The port must be between 1024 and 65535")
	case !strings.HasPrefix(p.HealthPath, "/") || strings.ContainsAny(p.HealthPath, " \r\n"):
		return userError("The health check path must start with /")
	case !goodDomain.MatchString(p.Domain) || p.Domain == s.Domain:
		return userError("That web address isn't valid")
	}
	if err := checkEnv(p.Env); err != nil {
		return err
	}
	projects, err := s.Store.Projects(r.Context())
	if err != nil {
		return err
	}
	for _, other := range projects {
		if other.Name == p.Name || other.Domain == p.Domain {
			return userError("Another project already uses that name or web address")
		}
	}
	if err := s.Store.AddProject(r.Context(), p); err != nil {
		return err
	}
	if p, err = s.Store.Project(r.Context(), p.Name); err != nil {
		return err
	}
	if err := s.Deployer.Changed(r.Context()); err != nil {
		return err
	}
	if _, err := s.Deployer.Push(r.Context(), p, "", "First version"); err != nil {
		return err
	}
	reply(w, http.StatusCreated, p)
	return nil
}

func (s *Server) showProject(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	list, err := s.recent(r.Context(), p, 30)
	if err != nil {
		return err
	}
	previewEnv, err := s.Store.PreviewEnv(r.Context(), p.ID)
	if err != nil {
		return err
	}
	previews, err := s.Store.Previews(r.Context(), p.ID)
	if err != nil {
		return err
	}
	rows, err := s.rows(r.Context(), previews, 1)
	if err != nil {
		return err
	}
	parent := ""
	if p.Parent != 0 {
		of, err := s.Store.ProjectByID(r.Context(), p.Parent)
		if err != nil {
			return err
		}
		parent = of.Name
	}
	reply(w, http.StatusOK, map[string]any{"project": p, "versions": list, "settings": names(p.Env),
		"previewSettings": names(previewEnv), "previews": rows, "parent": parent})
	return nil
}

// names returns only the names of settings, because the values may be passwords.
func names(env map[string]string) []string {
	return append([]string{}, slices.Sorted(maps.Keys(env))...)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	if err := s.Deployer.Delete(context.WithoutCancel(r.Context()), p); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// setEnv changes some settings. An empty value removes one. The new values take
// effect with the next version.
func (s *Server) setEnv(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	if p.Env == nil {
		p.Env = map[string]string{}
	}
	if err := changeEnv(w, r, p.Env); err != nil {
		return err
	}
	if err := s.Store.SetEnv(r.Context(), p.ID, p.Env); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// setPreviewEnv does the same for the settings that previews get.
func (s *Server) setPreviewEnv(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	env, err := s.Store.PreviewEnv(r.Context(), p.ID)
	if err != nil {
		return err
	}
	if err := changeEnv(w, r, env); err != nil {
		return err
	}
	if err := s.Store.SetPreviewEnv(r.Context(), p.ID, env); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func changeEnv(w http.ResponseWriter, r *http.Request, env map[string]string) error {
	var in map[string]string
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := checkEnv(in); err != nil {
		return err
	}
	for k, v := range in {
		if v == "" {
			delete(env, k)
		} else {
			env[k] = v
		}
	}
	return nil
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	v, err := s.Deployer.Push(r.Context(), p, "", "Started from the dashboard")
	if err != nil {
		return err
	}
	reply(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) rollBack(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	var in struct{ Version int64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	to, err := s.Store.Version(r.Context(), in.Version)
	if err != nil {
		return err
	}
	// Once started, it finishes even if you close the page.
	if err := s.Deployer.RollBack(context.WithoutCancel(r.Context()), p, to); err != nil {
		if errors.Is(err, deploy.ErrCantRollBack) {
			return err
		}
		return userError("Going back didn't work, so nothing changed: " + err.Error())
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) output(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Store.Project(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	v, err := s.Store.Version(r.Context(), p.Live)
	if err != nil {
		return err
	}
	out, err := s.Deployer.Docker.Output(r.Context(), v.Container, 200)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, err = io.WriteString(w, out)
	return err
}

// logs sends a version's log lines as they are written.
func (s *Server) logs(w http.ResponseWriter, r *http.Request) error {
	var id int64
	if _, err := fmt.Sscan(r.PathValue("id"), &id); err != nil {
		return store.ErrNotFound
	}
	if _, err := s.Store.Version(r.Context(), id); err != nil {
		return err
	}
	stream(w, r, func(after int64) ([]store.LogLine, bool, error) {
		// Look at the state first, so lines written before the end aren't missed.
		v, err := s.Store.Version(r.Context(), id)
		if err != nil {
			return nil, false, err
		}
		lines, err := s.Store.Logs(r.Context(), id, after)
		return lines, v.State != store.Waiting && v.State != store.Building && v.State != store.Starting, err
	})
	return nil
}

// stream sends new log lines until next says there won't be any more. The
// browser reconnects by itself and tells us the last line it saw.
func stream(w http.ResponseWriter, r *http.Request, next func(after int64) (lines []store.LogLine, finished bool, err error)) {
	var after int64
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		_, _ = fmt.Sscan(last, &after)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	out := http.NewResponseController(w)
	for {
		lines, finished, err := next(after)
		if err != nil {
			return // the answer has started, so all we can do is stop
		}
		_ = out.SetWriteDeadline(time.Now().Add(15 * time.Second))
		for _, l := range lines {
			text, err := json.Marshal(l.Text)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", l.ID, text); err != nil {
				return // they left
			}
			after = l.ID
		}
		if finished && len(lines) == 0 {
			_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
			_ = out.Flush()
			return
		}
		if _, err := fmt.Fprint(w, ": still here\n\n"); err != nil {
			return
		}
		if err := out.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(400 * time.Millisecond):
		}
	}
}
