package deploy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deploy-platform/internal/store"
)

// pull sends what GitHub sends about a pull request. change can alter it.
func (p *platform) pull(r repo, action string, number int, commit string, change func(pr map[string]any)) string {
	p.t.Helper()
	repo := map[string]string{"html_url": "file://" + r.dir}
	pr := map[string]any{"title": fmt.Sprint("Idea ", number), "user": map[string]string{"type": "User"},
		"base": map[string]string{"ref": "main"}, "head": map[string]any{"ref": "idea", "sha": commit, "repo": repo}}
	if change != nil {
		change(pr)
	}
	code, out := p.hook("pull_request", map[string]any{"action": action, "number": number, "repository": repo, "pull_request": pr}, secret)
	if code != 202 {
		p.t.Fatalf("pull request %s: %d %s", action, code, out)
	}
	return out
}

func (p *platform) waitUntilGone(name string) {
	p.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "name=^deploy-"+name+"-[0-9]+$").Output()
		if code, _ := p.visit(name); code == 404 && len(out) == 0 {
			return
		}
	}
	p.t.Fatalf("%s is still there", name)
}

func TestPreviews(t *testing.T) {
	t.Parallel()
	p, r := start(t, filepath.Join(t.TempDir(), "p.db")), newRepo(t)
	r.commit("Real", node(fmt.Sprintf(hello, "real")))
	p.add("shop", r, map[string]any{"env": map[string]string{"GREETING": "SECRET"}})
	p.waitFor("shop", 1, store.Live)
	if code, out := p.api("PUT", "/api/projects/shop/preview-env", map[string]string{"GREETING": "pretend"}); code != 204 {
		t.Fatalf("%d %s", code, out)
	}
	r.git("checkout", "-q", "-b", "idea")
	idea := r.commit("Try it", node(fmt.Sprintf(hello, "idea")))

	// Code from strangers and bots must not run here.
	for name, change := range map[string]func(map[string]any){
		"fork": func(pr map[string]any) {
			pr["head"].(map[string]any)["repo"] = map[string]string{"html_url": "https://github.com/someone/shop"}
		},
		"deleted fork": func(pr map[string]any) { pr["head"].(map[string]any)["repo"] = nil },
		"bot":          func(pr map[string]any) { pr["user"] = map[string]string{"type": "Bot"} },
		"other branch": func(pr map[string]any) { pr["base"] = map[string]string{"ref": "old"} },
		"strange name": func(pr map[string]any) { pr["head"].(map[string]any)["ref"] = "--upload-pack=x" },
	} {
		if out := p.pull(r, "opened", 1, idea, change); !strings.Contains(out, `"started":0`) {
			t.Errorf("%s got a preview: %s", name, out)
		}
	}

	if out := p.pull(r, "opened", 1, idea, nil); !strings.Contains(out, `"started":1`) {
		t.Fatal(out)
	}
	p.pull(r, "opened", 1, idea, nil) // the same message again
	p.waitFor("shop-pr-1", 1, store.Live)
	p.mustSee("shop-pr-1", "idea pretend") // and never the real setting
	p.mustSee("shop", "real SECRET")
	if n := len(p.versions("shop-pr-1")); n != 1 {
		t.Errorf("%d versions after the same message twice", n)
	}

	// Another push updates it, and a push to its branch doesn't build it twice.
	better := r.commit("Better", node(fmt.Sprintf(hello, "better")))
	p.pull(r, "synchronize", 1, better, nil)
	if _, out := p.hook("push", map[string]any{"ref": "refs/heads/idea", "after": better, "repository": map[string]string{"html_url": "file://" + r.dir}}, secret); !strings.Contains(out, `"started":0`) {
		t.Errorf("the branch was built twice: %s", out)
	}
	p.waitFor("shop-pr-1", 2, store.Live)
	p.mustSee("shop-pr-1", "better pretend")

	// The dashboard lists it with its project, and not among the projects.
	if _, out := p.api("GET", "/api/projects", nil); strings.Contains(out, "shop-pr-1") {
		t.Errorf("a preview is listed as a project: %s", out)
	}
	_, out := p.api("GET", "/api/projects/shop", nil)
	var shop struct {
		Previews []struct {
			Name, Title string
			Pull        int
			Versions    []store.Version
		}
		PreviewSettings []string
	}
	if err := json.Unmarshal([]byte(out), &shop); err != nil {
		t.Fatal(err)
	}
	if len(shop.Previews) != 1 || shop.Previews[0].Title != "Idea 1" || shop.Previews[0].Pull != 1 || len(shop.Previews[0].Versions) != 1 || len(shop.PreviewSettings) != 1 || strings.Contains(out, "pretend") {
		t.Errorf("project page: %s", out)
	}
	if _, out := p.api("GET", "/api/projects/shop-pr-1", nil); !strings.Contains(out, `"parent":"shop"`) {
		t.Errorf("preview page: %s", out)
	}

	// Closing it takes it away, even while a new version is being built.
	slow := node(fmt.Sprintf(hello, "slow"))
	slow["package.json"] = `{"scripts":{"build":"sleep 2","start":"node server.js"}}`
	p.pull(r, "synchronize", 1, r.commit("Slow", slow), nil)
	p.waitFor("shop-pr-1", 3, store.Building)
	p.pull(r, "closed", 1, better, nil)
	p.waitUntilGone("shop-pr-1")
	p.mustSee("shop", "real SECRET")

	// Deleting a project takes its previews along.
	p.pull(r, "opened", 2, idea, nil)
	p.waitFor("shop-pr-2", 1, store.Live)
	if code, out := p.api("DELETE", "/api/projects/shop", nil); code != 204 {
		t.Fatalf("delete: %d %s", code, out)
	}
	p.waitUntilGone("shop-pr-2")
	if left, _ := p.db.Projects(context.Background()); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestOnlyTheNewestPreviewsStay(t *testing.T) {
	t.Parallel()
	p, r := start(t, filepath.Join(t.TempDir(), "p.db")), newRepo(t)
	page := r.commit("Page", map[string]string{"index.html": "page"})
	p.add("many", r, nil)
	other := newRepo(t)
	other.commit("Page", map[string]string{"index.html": "page"})
	p.add("many-pr-9", other, nil) // a real project with a preview's name
	p.waitFor("many", 1, store.Live)
	p.waitFor("many-pr-9", 1, store.Live)
	for i := range 4 {
		p.pull(r, "opened", i+1, page, nil)
	}
	p.waitFor("many-pr-4", 1, store.Live)
	p.waitUntilGone("many-pr-1")
	p.mustSee("many-pr-2", "page")
	if out := p.pull(r, "opened", 9, page, nil); !strings.Contains(out, `"started":0`) {
		t.Errorf("a preview replaced a real project: %s", out)
	}
	p.pull(r, "closed", 9, page, nil)
	p.mustSee("many-pr-9", "page")
	if code, _ := p.api("DELETE", "/api/projects/many", nil); code != 204 {
		t.Error("delete", code)
	}
}
