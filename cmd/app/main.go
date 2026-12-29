// Command app is the whole platform: the front door, the dashboard, and the
// worker that builds and starts projects.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"deploy-platform/internal/api"
	"deploy-platform/internal/deploy"
	"deploy-platform/internal/docker"
	"deploy-platform/internal/router"
	"deploy-platform/internal/store"
	"deploy-platform/internal/visitors"
	"deploy-platform/web"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	// ctx is cancelled on Ctrl+C or when the host asks us to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	password, secret := os.Getenv("PASSWORD"), os.Getenv("WEBHOOK_SECRET")
	if len(password) < 12 || len(secret) < 12 {
		return errors.New("set PASSWORD and WEBHOOK_SECRET to at least 12 characters each")
	}
	db, err := store.Open(env("DATABASE", "platform.db"))
	if err != nil {
		return err
	}
	defer db.Close()

	dock := docker.Docker{Network: os.Getenv("NETWORK"), Builder: os.Getenv("BUILDER")}
	if err := dock.MakeBuilder(ctx, env("BUILD_MEMORY", "1g")); err != nil {
		return err
	}
	domain, secure := env("DOMAIN", "localhost"), env("HTTPS", "no") == "yes"
	door := &router.Router{Store: db, Log: log, Domain: domain}
	deployer := &deploy.Deployer{
		Store: db, Docker: dock, Log: log, Changed: door.Reload, GitHubToken: os.Getenv("GITHUB_TOKEN"),
		GitHubAPI: "https://api.github.com", Secure: secure,
		BuildTime: 10 * time.Minute, StartTime: time.Minute, DrainTime: 10 * time.Second,
		CheckEvery: 2 * time.Second, NewFor: 10 * time.Minute,
	}
	// Visitors can upload apps once there's an address to put them on.
	var guests *visitors.Service
	if apps := os.Getenv("VISITORS_DOMAIN"); apps != "" {
		scheme := "http://"
		if secure {
			scheme = "https://"
		}
		guests = &visitors.Service{
			Store: db, Log: log, Domain: apps, Home: scheme + domain, Secure: secure, Building: &deployer.Building,
			Boxes: visitors.Boxes{Dir: env("VISITORS_DIR", "visitors"), Volume: os.Getenv("VISITORS_VOLUME")},
			Npm:   "https://registry.npmjs.org", BadList: "https://api.osv.dev/v1/querybatch",
			BuildTime: 3 * time.Minute, StartTime: 30 * time.Second, SleepAfter: 5 * time.Minute,
		}
		if err := guests.Recover(ctx); err != nil {
			return err
		}
		door.Visitors = guests
	}
	door.Dashboard = (&api.Server{
		Store: db, Deployer: deployer, Log: log, Pages: web.Handler(), Password: password, WebhookSecret: secret,
		Domain: domain, AppsDomain: env("APPS_DOMAIN", "apps.localhost"),
		Visitors: guests, Secure: secure, AnyRepo: env("ANY_REPO", "no") == "yes",
	}).Handler()
	if err := deployer.Recover(ctx); err != nil {
		return err
	}

	srv := &http.Server{Addr: env("ADDR", "127.0.0.1:8080"), Handler: door, ReadHeaderTimeout: 5 * time.Second}

	// If the web server can't start, cancel also stops the background work.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var background sync.WaitGroup
	background.Go(func() { deployer.Run(ctx) })
	background.Go(func() { deployer.Watch(ctx) })
	if guests != nil {
		background.Go(func() { guests.Run(ctx) })
		background.Go(func() { guests.Sweep(ctx) })
	}

	failed := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr)
		failed <- srv.ListenAndServe()
	}()
	select {
	case err = <-failed:
	case <-ctx.Done():
		log.Info("stopping")
		stopCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if err = srv.Shutdown(stopCtx); errors.Is(err, context.DeadlineExceeded) {
			err = srv.Close() // someone is still watching a log
		}
	}
	cancel()
	background.Wait()
	return err
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
