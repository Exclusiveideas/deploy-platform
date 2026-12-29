package deploy

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"deploy-platform/internal/store"
)

func TestGitHubHearsAboutPreviews(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	heard := ""
	gitHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		heard += r.URL.Path + " " + r.Header.Get("Authorization") + " " + string(b)
		w.WriteHeader(http.StatusCreated)
	}))
	defer gitHub.Close()
	d := &Deployer{Store: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), GitHubToken: "token", GitHubAPI: gitHub.URL, Secure: true}
	if err := db.AddProject(ctx, store.Project{Name: "shop", Repo: "https://github.com/me/shop", Branch: "main", Domain: "shop.test", Port: 3000, HealthPath: "/"}); err != nil {
		t.Fatal(err)
	}
	shop, err := db.Project(ctx, "shop")
	if err != nil {
		t.Fatal(err)
	}
	preview, err := db.SavePreview(ctx, shop, 4, "idea", "Idea", "shop-pr-4.test")
	if err != nil {
		t.Fatal(err)
	}
	d.tellGitHub(ctx, store.Version{ProjectID: shop.ID, Commit: "abc", State: store.Live})
	if heard != "" {
		t.Errorf("the real project isn't a preview: %s", heard)
	}
	d.tellGitHub(ctx, store.Version{ProjectID: preview.ID, Commit: "abc", State: store.Live})
	for _, want := range []string{"/repos/me/shop/statuses/abc", "Bearer token", `"success"`, "https://shop-pr-4.test"} {
		if !strings.Contains(heard, want) {
			t.Errorf("GitHub heard %s, without %s", heard, want)
		}
	}
}
