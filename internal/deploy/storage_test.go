package deploy_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deploy-platform/internal/store"
)

// Each start adds a line to a file, so a visit shows which versions wrote there.
const keeps = `const fs = require('fs'), file = process.env.STORAGE_DIR + '/list'
fs.appendFileSync(file, 'NAME,')
require('http').createServer((q, r) => r.end(fs.readFileSync(file) + '.')).listen(process.env.PORT)`

func volumes(t *testing.T, project string) []string {
	t.Helper()
	out, err := exec.Command("docker", "volume", "ls", "-q", "--filter", "name=^deploy-"+project+"-").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(out))
}

func TestFilesOutliveVersions(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "p.db")
	p, r := start(t, path), newRepo(t)
	app := func(name string) map[string]string { return node(strings.Replace(keeps, "NAME", name, 1)) }
	r.commit("One", app("one"))
	p.add("keep", r, nil)
	first := p.waitFor("keep", 1, store.Live)
	p.mustSee("keep", "one,.")

	// A project's own Dockerfile gets the same folder.
	two := app("two")
	two["Dockerfile"] = "FROM node:22-alpine\nCOPY . .\nCMD [\"node\", \"server.js\"]\n"
	p.push(r, r.commit("Two", two), "Two", secret)
	p.waitFor("keep", 2, store.Live)
	p.mustSee("keep", "one,two,.")

	// A preview starts with nothing, and can't change the real files.
	r.git("checkout", "-q", "-b", "idea")
	p.pull(r, "opened", 1, r.commit("Idea", app("idea")), nil)
	p.waitFor("keep-pr-1", 1, store.Live)
	p.mustSee("keep-pr-1", "idea,.")
	if n := len(volumes(t, "keep")); n != 2 {
		t.Errorf("%d storage folders for a project and its preview", n)
	}
	p.pull(r, "closed", 1, "", nil)
	p.waitUntilGone("keep-pr-1")

	keepProject, err := p.db.Project(t.Context(), "keep")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.d.RollBack(t.Context(), keepProject, p.waitFor("keep", first.Number, store.Old)); err != nil {
		t.Fatal(err)
	}
	live := p.waitFor("keep", 3, store.Live)
	p.mustSee("keep", "one,two,one,.")

	p.stop()
	if out, err := exec.Command("docker", "stop", "-t", "1", live.Container).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	p = start(t, path)
	p.mustSee("keep", "one,two,one,one,.")

	if code, out := p.api("DELETE", "/api/projects/keep", nil); code != 204 {
		t.Fatalf("delete: %d %s", code, out)
	}
	if left := volumes(t, "keep"); len(left) != 0 {
		t.Errorf("files left behind: %v", left)
	}
	// Someone new with the same name doesn't get the old files.
	p.add("keep", r, map[string]any{"branch": "idea"})
	p.waitFor("keep", 1, store.Live)
	p.mustSee("keep", "idea,.")
}
