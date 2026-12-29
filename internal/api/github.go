package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"deploy-platform/internal/store"
)

// hook hears about new code from GitHub. GitHub signs each message with the
// secret we share, so nobody else can start a build.
func (s *Server) hook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		problem(w, http.StatusRequestEntityTooLarge, "Too large")
		return
	}
	m := hmac.New(sha256.New, []byte(s.WebhookSecret))
	m.Write(body)
	if !hmac.Equal([]byte(r.Header.Get("X-Hub-Signature-256")), []byte("sha256="+hex.EncodeToString(m.Sum(nil)))) {
		problem(w, http.StatusUnauthorized, "Wrong signature")
		return
	}
	var event interface {
		handle(context.Context, *Server, store.Project) (bool, error)
		from() string
	}
	switch r.Header.Get("X-GitHub-Event") {
	case "push":
		event = &push{}
	case "pull_request":
		event = &pullRequest{}
	default:
		return // GitHub sends a "ping" when you set it up
	}
	if err := json.Unmarshal(body, event); err != nil {
		problem(w, http.StatusBadRequest, "I couldn't read that")
		return
	}
	projects, err := s.Store.Projects(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	started := 0
	for _, p := range projects {
		if p.Pull > 0 || !strings.EqualFold(p.Repo, event.from()) {
			continue
		}
		yes, err := event.handle(r.Context(), s, p)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if yes {
			started++
		}
	}
	reply(w, http.StatusAccepted, map[string]int{"started": started})
}

type repository struct {
	URL string `json:"html_url"`
}

type push struct {
	Ref        string
	After      string
	Deleted    bool
	Repository repository
	HeadCommit struct{ Message string } `json:"head_commit"`
}

func (e *push) from() string { return e.Repository.URL }

func (e *push) handle(ctx context.Context, s *Server, p store.Project) (bool, error) {
	if e.Deleted || e.Ref != "refs/heads/"+p.Branch {
		return false, nil
	}
	title, _, _ := strings.Cut(e.HeadCommit.Message, "\n")
	return s.start(ctx, p, e.After, title)
}

type pullRequest struct {
	Action      string
	Number      int64
	Repository  repository
	PullRequest struct {
		Title string
		User  struct{ Type string }
		Base  struct{ Ref string }
		Head  struct {
			Ref, SHA string
			Repo     *repository // nil when a fork was deleted
		}
	} `json:"pull_request"`
}

func (e *pullRequest) from() string { return e.Repository.URL }

func (e *pullRequest) handle(ctx context.Context, s *Server, p store.Project) (bool, error) {
	pr := e.PullRequest
	switch e.Action {
	case "closed":
		defer s.Deployer.Wake()
		return false, s.Store.ClosePreview(ctx, p.ID, e.Number)
	case "opened", "reopened", "synchronize":
	default:
		return false, nil
	}
	// Anyone can open a pull request from a fork, and bots bring in code that
	// nobody has read yet. My projects run without the locked box, so only code
	// from someone who can write to the repository gets a preview.
	if pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.URL, p.Repo) || pr.User.Type == "Bot" {
		return false, nil
	}
	if pr.Base.Ref != p.Branch || !goodBranch.MatchString(pr.Head.Ref) {
		return false, nil
	}
	preview, err := s.Store.SavePreview(ctx, p, e.Number, pr.Head.Ref, tidy(pr.Title, 200), fmt.Sprintf("%s-pr-%d.%s", p.Name, e.Number, s.AppsDomain))
	if errors.Is(err, store.ErrNameTaken) {
		s.Log.Warn("no preview", "project", p.Name, "pull", e.Number, "error", err)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := s.Deployer.Changed(ctx); err != nil {
		return false, err
	}
	return s.start(ctx, preview, pr.Head.SHA, "New code")
}

// start builds a commit, unless we already have it: GitHub may send the same
// message twice.
func (s *Server) start(ctx context.Context, p store.Project, commit, message string) (bool, error) {
	recent, err := s.Store.Recent(ctx, p.ID, 1)
	if err != nil {
		return false, err
	}
	if len(recent) > 0 && recent[0].Commit == commit && recent[0].State != store.Failed {
		return false, nil
	}
	_, err = s.Deployer.Push(ctx, p, commit, message)
	return err == nil, err
}
