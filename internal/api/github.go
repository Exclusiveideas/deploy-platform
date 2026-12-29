package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"deploy-platform/internal/store"
)

// push hears about new code from GitHub. GitHub signs each message with the
// secret we share, so nobody else can start a build.
func (s *Server) push(w http.ResponseWriter, r *http.Request) {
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
	if r.Header.Get("X-GitHub-Event") != "push" {
		return // GitHub sends a "ping" when you set it up
	}
	var in struct {
		Ref        string
		After      string
		Deleted    bool
		Repository struct {
			URL string `json:"html_url"`
		}
		HeadCommit struct{ Message string } `json:"head_commit"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		problem(w, http.StatusBadRequest, "I couldn't read that")
		return
	}
	if in.Deleted {
		return
	}
	projects, err := s.Store.Projects(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	started := 0
	for _, p := range projects {
		if !strings.EqualFold(p.Repo, in.Repository.URL) || in.Ref != "refs/heads/"+p.Branch {
			continue
		}
		// GitHub may send the same push twice.
		recent, err := s.Store.Recent(r.Context(), p.ID, 1)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(recent) > 0 && recent[0].Commit == in.After && recent[0].State != store.Failed {
			continue
		}
		title, _, _ := strings.Cut(in.HeadCommit.Message, "\n")
		if _, err := s.Deployer.Push(r.Context(), p, in.After, title); err != nil {
			s.fail(w, r, err)
			return
		}
		started++
	}
	reply(w, http.StatusAccepted, map[string]int{"started": started})
}
