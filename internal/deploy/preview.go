package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"deploy-platform/internal/store"
)

// A preview is a normal project that follows one pull request, so it's built,
// checked and switched the same way. It gets its own address, less memory, and
// none of the real project's settings.

// keepPreviews is how many previews stay online on the whole server.
const keepPreviews = 3

// tidyPreviews removes previews whose pull request is closed, and the ones that
// went longest without new code when there are too many. Run calls it between
// builds, so it never removes a preview that's being built.
func (d *Deployer) tidyPreviews(ctx context.Context) {
	list, err := d.Store.Previews(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			d.Log.Error("look for previews", "error", err)
		}
		return
	}
	kept := 0
	for _, p := range list {
		if p.Open && kept < keepPreviews {
			kept++
			continue
		}
		if err := d.Delete(ctx, p); err != nil && !errors.Is(err, ErrBuilding) {
			d.Log.Error("remove preview", "project", p.Name, "error", err)
		}
	}
}

var github = &http.Client{Timeout: 5 * time.Second}

// tellGitHub shows a preview's state and link on its pull request. It needs a
// token that may write commit statuses. Without one, nothing else changes.
func (d *Deployer) tellGitHub(ctx context.Context, v store.Version) {
	if d.GitHubToken == "" || v.Commit == "" {
		return
	}
	p, err := d.Store.ProjectByID(ctx, v.ProjectID)
	repo, ours := strings.CutPrefix(p.Repo, "https://github.com/")
	if err != nil || p.Pull == 0 || !ours {
		return
	}
	state, text := "pending", "Building the preview"
	switch v.State {
	case store.Live:
		state, text = "success", "The preview is online"
	case store.Failed, store.Skipped:
		state, text = "failure", "The preview didn't work"
	}
	scheme := "http://"
	if d.Secure {
		scheme = "https://"
	}
	body, _ := json.Marshal(map[string]string{"state": state, "description": text, "context": "Preview of " + strings.TrimSuffix(p.Name, fmt.Sprint("-pr-", p.Pull)), "target_url": scheme + p.Domain})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.GitHubAPI+"/repos/"+repo+"/statuses/"+v.Commit, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+d.GitHubToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := github.Do(req)
	if err != nil {
		d.Log.Warn("tell GitHub about a preview", "error", err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		d.Log.Warn("GitHub didn't take the preview's state", "status", res.StatusCode)
	}
}
